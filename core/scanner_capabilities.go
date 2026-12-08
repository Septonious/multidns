package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// CapabilityResult distinguishes a negative observation from a test that
// was not run. The EDNS byte count is verified TXT data, not tunnel goodput.
type CapabilityResult struct {
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	RTTMS    int64  `json:"rtt_ms,omitempty"`
	TXTBytes int    `json:"txt_bytes,omitempty"`
}

var capabilityNames = []string{"NS", "TXT", "RND", "DPI", "EDNS", "NXD", "E2E"}

func detailedScan(o ScanOptions) bool {
	for _, check := range o.Checks {
		if check != "NS" && check != "E2E" {
			return true
		}
	}
	return false
}

func validateScanChecks(o ScanOptions) error {
	if o.Checks == nil {
		return nil
	} // original scanner API
	if len(o.Checks) == 0 {
		return fmt.Errorf("select at least one capability")
	}
	allowed := map[string]bool{}
	for _, k := range capabilityNames {
		allowed[k] = true
	}
	seen := map[string]bool{}
	for _, k := range o.Checks {
		if !allowed[k] || seen[k] {
			return fmt.Errorf("invalid or duplicate capability %q", k)
		}
		seen[k] = true
	}
	if detailedScan(o) && o.Ranges != "" {
		for _, ep := range inventoryTokens(o.Ranges) {
			if _, err := canonicalInventoryEndpoint(ep); err != nil {
				return fmt.Errorf("fixture checks require explicit IP endpoints: %w", err)
			}
		}
	}
	if o.Workers > 4 {
		return fmt.Errorf("detailed scan supports at most four workers")
	}
	if o.DiagnosticZone != "" {
		z := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(o.DiagnosticZone)), ".")
		if len(z) > 60 || !dns.IsFqdn(dns.Fqdn(z)) {
			return fmt.Errorf("invalid diagnostic zone")
		}
		for _, label := range strings.Split(z, ".") {
			if len(label) == 0 || len(label) > 63 {
				return fmt.Errorf("invalid diagnostic zone")
			}
			for _, r := range label {
				if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
					return fmt.Errorf("invalid diagnostic zone")
				}
			}
		}
	}
	return nil
}

func scanSelected(ctx context.Context, o ScanOptions, endpoint string, protector Protector) ScanResult {
	result := ScanResult{Endpoint: endpoint, Capabilities: map[string]CapabilityResult{}}
	for _, k := range capabilityNames {
		result.Capabilities[k] = CapabilityResult{Status: "untested"}
	}
	selected := map[string]bool{}
	for _, k := range o.Checks {
		selected[k] = true
	}
	p := o.Profile
	p.Pool = nil
	p.ResolverSettings = nil
	p.Groups = []Group{{Resolvers: []string{endpoint}}}
	p.TimeoutMS = o.TimeoutMS
	c, err := NewClientContext(ctx, p, protector)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	defer c.Close()
	zone := strings.TrimSuffix(strings.TrimSpace(o.DiagnosticZone), ".")
	nsZone := strings.TrimSuffix(strings.TrimSpace(o.NSZone), ".")
	if nsZone == "" {
		parts := strings.Split(p.Domain, ".")
		if len(parts) > 2 {
			nsZone = strings.Join(parts[1:], ".")
		} else {
			nsZone = p.Domain
		}
	}
	wait := func() error {
		if o.scanTicks == nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-o.scanTicks:
			return nil
		}
	}
	exchange := func(network, name string, qtype uint16, edns uint16) (*dns.Msg, int64, error) {
		if err := wait(); err != nil {
			return nil, 0, err
		}
		q := new(dns.Msg)
		q.SetQuestion(dns.Fqdn(name), qtype)
		if edns != 0 {
			q.SetEdns0(edns, false)
		}
		r, elapsed, e := scanExchange(ctx, c.dialer, time.Duration(o.TimeoutMS)*time.Millisecond, network, endpoint, q)
		if e != nil {
			return nil, 0, e
		}
		ms := max(1, elapsed.Milliseconds())
		if r == nil || !r.Response || r.Id != q.Id || len(r.Question) != 1 ||
			!strings.EqualFold(r.Question[0].Name, q.Question[0].Name) || r.Question[0].Qtype != qtype ||
			r.Question[0].Qclass != dns.ClassINET {
			return nil, ms, fmt.Errorf("response question mismatch")
		}
		result.Responding = true
		return r, ms, nil
	}
	mark := func(key string, ok bool, detail string, ms int64, bytes int) {
		state := "fail"
		if ok {
			state = "pass"
		}
		result.Capabilities[key] = CapabilityResult{Status: state, Detail: detail, RTTMS: ms, TXTBytes: bytes}
	}
	checkTXT := func(name, want string, edns uint16) (bool, int64, string) {
		r, ms, e := exchange(result.Transport, name, dns.TypeTXT, edns)
		if e != nil {
			return false, ms, e.Error()
		}
		if r.Truncated {
			return false, ms, "truncated"
		}
		if r.Rcode != dns.RcodeSuccess {
			return false, ms, "DNS error"
		}
		records := 0
		match := false
		for _, rr := range r.Answer {
			if t, ok := rr.(*dns.TXT); ok && strings.EqualFold(t.Hdr.Name, dns.Fqdn(name)) {
				records++
				match = strings.Join(t.Txt, "") == want
			}
		}
		if records != 1 || !match {
			return false, ms, "TXT record mismatch"
		}
		return true, ms, "verified"
	}
	// Independent UDP/TCP DNS transactions, not inferred from fallback.
	for _, netw := range []string{"udp", "tcp"} {
		r, ms, e := exchange(netw, nsZone, dns.TypeNS, 0)
		if e == nil && r != nil {
			if netw == "udp" {
				result.UDP = true
			} else {
				result.TCP = true
			}
			if result.Transport == "" {
				result.Transport = netw
				result.RTTMS = ms
			}
		}
	}
	if result.Transport == "" {
		result.Transport = "udp"
	}
	if selected["NS"] {
		r, ms, e := exchange(result.Transport, nsZone, dns.TypeNS, 0)
		ok := false
		if e == nil && !r.Truncated && r.Rcode == dns.RcodeSuccess {
			for _, rr := range append(append([]dns.RR(nil), r.Answer...), r.Ns...) {
				ns, yes := rr.(*dns.NS)
				if !yes || !strings.EqualFold(ns.Hdr.Name, dns.Fqdn(nsZone)) {
					continue
				}
				a, _, err := exchange(result.Transport, ns.Ns, dns.TypeA, 0)
				if err != nil || a.Truncated || a.Rcode != dns.RcodeSuccess {
					continue
				}
				for _, ar := range a.Answer {
					if _, yes := ar.(*dns.A); yes {
						ok = true
						break
					}
				}
				if ok {
					break
				}
			}
		}
		result.NS = ok
		mark("NS", ok, "NS delegation and A lookup", ms, 0)
	}
	if zone != "" {
		const expected = "multidns-probe-v1"
		if selected["TXT"] {
			ok, ms, d := checkTXT("txt."+zone, expected, 0)
			result.TXT = ok
			mark("TXT", ok, d, ms, 0)
		}
		if selected["RND"] {
			var token [8]byte
			if _, e := rand.Read(token[:]); e == nil {
				ok, ms, d := checkTXT(hex.EncodeToString(token[:])+".fresh."+zone, expected, 0)
				mark("RND", ok, d+" (fresh name; not proof of cache behavior)", ms, 0)
			}
		}
		// This is a long-name DNS integrity diagnostic, not a classifier of
		// filtering equipment or an attempt to circumvent a network policy.
		if selected["DPI"] {
			name := strings.Repeat("a", 55) + "." + strings.Repeat("b", 55) + ".fresh." + zone
			ok, ms, d := checkTXT(name, expected, 1232)
			mark("DPI", ok, d+" (long-name integrity only)", ms, 0)
		}
		if selected["EDNS"] {
			verified := 0
			var ms int64
			detail := ""
			// Fixed test records; a truncated/mismatched response is not a pass.
			for _, size := range []int{512, 768, 896, 1024} {
				want := make([]byte, size)
				for i := range want {
					want[i] = byte('A' + i%26)
				}
				ok, elapsed, d := checkTXT(fmt.Sprintf("size-%d.%s", size, zone), string(want), 1232)
				ms = elapsed
				detail = d
				if !ok {
					break
				}
				verified = size
			}
			mark("EDNS", verified >= 512, detail, ms, verified)
		}
		if selected["NXD"] {
			r, ms, e := exchange(result.Transport, "missing."+zone, dns.TypeA, 0)
			ok := e == nil && !r.Truncated && r.Rcode == dns.RcodeNameError && len(r.Answer) == 0
			mark("NXD", ok, "expected NXDOMAIN", ms, 0)
		}
	} else {
		for _, k := range []string{"TXT", "RND", "DPI", "EDNS", "NXD"} {
			if selected[k] {
				result.Capabilities[k] = CapabilityResult{Status: "untested", Detail: "configure an authorized diagnostic zone"}
			}
		}
	}
	if selected["E2E"] && wait() == nil {
		start := time.Now()
		probeCtx, cancel := context.WithTimeout(ctx, max(time.Second, time.Duration(3*o.TimeoutMS)*time.Millisecond))
		h := c.Diagnostic(probeCtx, endpoint)
		cancel()
		result.Tunnel = h.Healthy
		result.Responding = result.Responding || result.Tunnel
		ms := max(1, time.Since(start).Milliseconds())
		d := "authenticated stateless server response (not a stream transfer)"
		if !h.Healthy {
			d = h.Error
		} else {
			ms = max(1, int64(h.RTTMS))
			result.RTTMS = ms
		}
		mark("E2E", result.Tunnel, d, ms, 0)
	}
	if !result.Responding {
		result.Error = "no validated DNS response"
	}
	return result
}
