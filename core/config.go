package core

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Septonious/multidns/transport/v3/identity"
)

type Group struct {
	Name      string   `json:"name"`
	Resolvers []string `json:"resolvers"`
}
type Rule struct {
	Domain   string `json:"domain,omitempty"`
	Exact    bool   `json:"exact,omitempty"`
	CIDR     string `json:"cidr,omitempty"`
	Port     int    `json:"port,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Action   string `json:"action"`
}

// ResolverSettings specifies independently verified path limits. Zero uses
// the session defaults; these are hard ceilings, not speed targets.
type ResolverSettings struct {
 MTU int `json:"mtu,omitempty"`
 TXTBytes int `json:"txt_bytes,omitempty"`
 Transport string `json:"transport,omitempty"`
}
type Profile struct {
 Name string `json:"name"`
 Domain string `json:"domain"`
 ClientID string `json:"client_id,omitempty"`
 ProtocolVersion int `json:"protocol_version,omitempty"`
 Key string `json:"key"`
 Groups []Group `json:"groups"`
 Pool []string `json:"resolver_pool,omitempty"`
 Rules []Rule `json:"rules"`
 DefaultAction string `json:"default_action"`
 TimeoutMS int `json:"timeout_ms"`
 LatencyTargetMS int `json:"latency_target_ms,omitempty"`
 RaceResolvers bool `json:"race_resolvers,omitempty"`
 MaxQPS int `json:"max_qps,omitempty"`
 PathQPS int `json:"path_qps,omitempty"`
 MaxFlight int `json:"max_flight,omitempty"`
 UpWireBPS int `json:"up_wire_bps,omitempty"`
 DownWireBPS int `json:"down_wire_bps,omitempty"`
 ResolverSettings map[string]ResolverSettings `json:"resolver_settings,omitempty"`
 AppMode string `json:"app_mode"`
 Apps []string `json:"apps"`
}

func ParseProfile(s string) (Profile, error) {
	var p Profile
	e := json.Unmarshal([]byte(s), &p)
	if e == nil {
		e = p.Validate()
	}
	return p, e
}
func (p *Profile) Validate() error {
	p.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(p.Domain)), ".")
	if p.Domain == "" || len(p.Domain) > 100 {
		return fmt.Errorf("tunnel domain must be 1..100 characters")
	}
	for _, l := range strings.Split(p.Domain, ".") {
		if len(l) == 0 || len(l) > 63 {
			return fmt.Errorf("invalid domain label")
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return fmt.Errorf("invalid domain")
			}
		}
	}
 if p.ProtocolVersion!=0&&p.ProtocolVersion!=2&&p.ProtocolVersion!=3{return fmt.Errorf("unsupported protocol version")}
 if p.ProtocolVersion==3{
  if _,e:=identity.ParseUserID(p.ClientID);e!=nil{return fmt.Errorf("Rev3 requires an eight-digit user ID")}
  if _,e:=identity.ParseCredential(p.Key);e!=nil{return fmt.Errorf("Rev3 requires a nonzero 128-bit hexadecimal credential")}
 }else if len(p.Key)<16{return fmt.Errorf("authentication key must contain at least 16 characters")}
 if p.LatencyTargetMS==0{p.LatencyTargetMS=30}
 if p.LatencyTargetMS<5||p.LatencyTargetMS>500{return fmt.Errorf("latency target must be 5..500 ms")}
 if p.MaxQPS==0{p.MaxQPS=500}
 if p.PathQPS==0{p.PathQPS=40}
 if p.MaxFlight==0{p.MaxFlight=128}
 if p.UpWireBPS==0{p.UpWireBPS=200000}
 if p.DownWireBPS==0{p.DownWireBPS=800000}
 if p.MaxQPS<1||p.MaxQPS>10000||p.PathQPS<1||p.PathQPS>1000||p.MaxFlight<1||p.MaxFlight>512||
 p.UpWireBPS<1024||p.DownWireBPS<1024{return fmt.Errorf("invalid physical transaction or wire byte limits")}
 helloLabel,helloSize:=v2HelloLabel,59
 if p.ProtocolVersion==3{helloLabel,helloSize=v3HelloLabel,71}
 if _,e:=v2Query(helloLabel,make([]byte,helloSize),p.Domain,1232);e!=nil{return fmt.Errorf("domain does not leave enough space for handshake")}
 if p.ProtocolVersion==3&&v3UploadCapacity(p.Domain)<32{return fmt.Errorf("domain does not leave enough Rev3 payload space")}
 normalized:=map[string]ResolverSettings{}
 for addr,s:=range p.ResolverSettings{
  ep,e:=Endpoint(addr);if e!=nil{return e}
  if s.MTU!=0&&(s.MTU<512||s.MTU>1232){return fmt.Errorf("DNS MTU must be 512..1232")}
  if s.TXTBytes!=0&&(s.TXTBytes<64||s.TXTBytes>1024){return fmt.Errorf("TXT limit must be 64..1024 bytes")}
  if s.Transport!=""&&s.Transport!="auto"&&s.Transport!="udp"&&s.Transport!="tcp"{return fmt.Errorf("transport must be auto, udp or tcp")}
  normalized[ep]=s
 }
 p.ResolverSettings=normalized
	if p.DefaultAction == "" {
		p.DefaultAction = "tunnel"
	}
	if !validAction(p.DefaultAction) {
		return fmt.Errorf("invalid default action")
	}
	if p.TimeoutMS == 0 {
		p.TimeoutMS = 2000
	}
	if p.TimeoutMS < 100 || p.TimeoutMS > 30000 {
		return fmt.Errorf("timeout must be 100..30000 ms")
	}
	if len(p.Groups) == 0 && len(p.Pool) > 0 {
		p.Groups = []Group{{Name: "Candidates", Resolvers: append([]string(nil), p.Pool...)}}
	}
	if len(p.Groups) == 0 {
		return fmt.Errorf("at least one resolver group is required")
	}
	n := 0
	seen := map[string]bool{}
	for i := range p.Groups {
		g := &p.Groups[i]
		if len(g.Resolvers) == 0 {
			return fmt.Errorf("group %d is empty", i+1)
		}
		for j, s := range g.Resolvers {
			a, e := Endpoint(s)
			if e != nil {
				return e
			}
			if seen[a] {
				return fmt.Errorf("duplicate resolver %s", a)
			}
			seen[a] = true
			g.Resolvers[j] = a
			n++
		}
	}
	poolSeen := map[string]bool{}
	for _, g := range p.Groups {
		for _, addr := range g.Resolvers {
			poolSeen[addr] = true
		}
	}
	for i, addr := range p.Pool {
		normalized, e := Endpoint(addr)
		if e != nil {
			return e
		}
		p.Pool[i] = normalized
		poolSeen[normalized] = true
	}
	if len(poolSeen) > 100 {
		return fmt.Errorf("maximum 100 candidate resolvers")
	}
	if n > 100 {
		return fmt.Errorf("maximum 100 active resolvers")
	}
	if p.AppMode != "" && p.AppMode != "all" && p.AppMode != "include" && p.AppMode != "exclude" {
		return fmt.Errorf("invalid app mode")
	}
	if p.AppMode == "include" && len(p.Apps) == 0 {
		return fmt.Errorf("select at least one included app")
	}
	for _, r := range p.Rules {
		if !validAction(r.Action) {
			return fmt.Errorf("invalid rule action")
		}
		if r.CIDR != "" {
			if _, e := netip.ParsePrefix(r.CIDR); e != nil {
				return e
			}
		}
		if r.Port < 0 || r.Port > 65535 {
			return fmt.Errorf("invalid rule port")
		}
		if r.Protocol != "" && r.Protocol != "tcp" && r.Protocol != "udp" {
			return fmt.Errorf("invalid rule protocol")
		}
	}
	return nil
}
func validAction(a string) bool { return a == "direct" || a == "tunnel" || a == "block" }
func Endpoint(s string) (string, error) {
	s = strings.TrimSpace(s)
	if ip, e := netip.ParseAddr(s); e == nil {
		return net.JoinHostPort(ip.String(), "53"), nil
	}
	h, p, e := net.SplitHostPort(s)
	if e != nil {
		return "", fmt.Errorf("invalid resolver %q; use IP or IP:port", s)
	}
	if _, e = netip.ParseAddr(h); e != nil {
		return "", fmt.Errorf("resolver must be an IP address")
	}
	port, e := strconv.Atoi(p)
	if e != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid resolver port")
	}
	return net.JoinHostPort(h, strconv.Itoa(port)), nil
}
func (p Profile) Route(host string, port int, proto string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	ip, ipErr := netip.ParseAddr(host)
	for _, r := range p.Rules {
		if r.Port != 0 && r.Port != port || r.Protocol != "" && r.Protocol != proto {
			continue
		}
		if r.Domain != "" {
			d := strings.TrimSuffix(strings.ToLower(r.Domain), ".")
			if host != d && (r.Exact || !strings.HasSuffix(host, "."+d)) {
				continue
			}
		}
		if r.CIDR != "" {
			prefix, e := netip.ParsePrefix(r.CIDR)
			if e != nil || ipErr != nil || !prefix.Contains(ip) {
				continue
			}
		}
		return r.Action
	}
	return p.DefaultAction
}

func (p Profile) ResolverPool() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, g := range p.Groups {
		for _, a := range g.Resolvers {
			if !seen[a] {
				seen[a] = true
				out = append(out, a)
			}
		}
	}
	for _, a := range p.Pool {
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}
