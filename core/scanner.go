package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

)

type ScanOptions struct {
	Checks []string `json:"checks,omitempty"`
	DiagnosticZone string `json:"diagnostic_zone,omitempty"`
	scanTicks <-chan time.Time
	ResumeAt  uint64  `json:"resume_at"`
	Ranges    string  `json:"ranges"`
	Workers   int     `json:"workers"`
	TimeoutMS int     `json:"timeout_ms"`
	Profile   Profile `json:"profile"`
	NSZone    string  `json:"ns_zone"`
}
type ScanResult struct {
	Capabilities map[string]CapabilityResult `json:"capabilities,omitempty"`
	UDP bool `json:"udp,omitempty"`
	TCP bool `json:"tcp,omitempty"`
	Transport  string `json:"transport,omitempty"`
	Index      uint64 `json:"index"`
	Endpoint   string `json:"endpoint"`
	Responding bool   `json:"responding"`
	TXT        bool   `json:"txt"`
	NS         bool   `json:"ns_a"`
	Tunnel     bool   `json:"tunnel"`
	RTTMS      int64  `json:"rtt_ms"`
	Error      string `json:"error,omitempty"`
}
type interval struct {
	lo, hi netip.Addr
	port   string
}

func parseRanges(input string) ([]interval, error) {
	out := []interval{}
	for _, s := range strings.FieldsFunc(input, func(r rune) bool { return r == '\n' || r == ',' || r == ' ' || r == '\r' || r == '\t' }) {
		var lo, hi netip.Addr
		port := "53"
		if p, e := netip.ParsePrefix(s); e == nil {
			p = p.Masked()
			lo = p.Addr()
			b := lo.AsSlice()
			bits := p.Bits()
			for i := range b {
				remaining := bits - i*8
				if remaining <= 0 {
					b[i] = 255
				} else if remaining < 8 {
					b[i] |= byte((1 << (8 - remaining)) - 1)
				}
			}
			hi, _ = netip.AddrFromSlice(b)
		} else if pair := strings.Split(s, "-"); len(pair) == 2 {
			var e error
			lo, e = netip.ParseAddr(pair[0])
			if e != nil {
				return nil, e
			}
			hi, e = netip.ParseAddr(pair[1])
			if e != nil {
				return nil, e
			}
		} else {
			a, e := Endpoint(s)
			if e != nil {
				return nil, e
			}
			host, p, _ := net.SplitHostPort(a)
			lo, _ = netip.ParseAddr(host)
			hi = lo
			port = p
		}
		if lo.Is4In6() {
			lo = lo.Unmap()
		}
		if hi.Is4In6() {
			hi = hi.Unmap()
		}
		if !lo.IsValid() || !hi.IsValid() || lo.Zone()!="" || hi.Zone()!="" || lo.BitLen() != hi.BitLen() || lo.Compare(hi) > 0 {
			return nil, fmt.Errorf("invalid range %s", s)
		}
		out = append(out, interval{lo, hi, port})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("enter at least one IP or range")
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].port != out[j].port {
			return out[i].port < out[j].port
		}
		return out[i].lo.Compare(out[j].lo) < 0
	})
	merged := []interval{}
	for _, r := range out {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			if last.port == r.port && last.lo.BitLen() == r.lo.BitLen() && (r.lo.Compare(last.hi) <= 0 || r.lo == last.hi.Next()) {
				if r.hi.Compare(last.hi) > 0 {
					last.hi = r.hi
				}
				continue
			}
		}
		merged = append(merged, r)
	}
	return merged, nil
}
// ValidateScan performs the same preflight as Scan without touching sockets
// or modifying persisted results.
func ValidateScan(o ScanOptions)error{
 _,e:=prepareScan(&o)
 return e
}
func prepareScan(o *ScanOptions)([]interval,error){
 if o.Checks==nil{o.Checks=[]string{"NS","E2E"}}
 if e:=validateScanChecks(*o);e!=nil{return nil,e}
 if o.Workers<1||o.Workers>4{return nil,fmt.Errorf("workers must be 1..4")}
 if o.TimeoutMS<100||o.TimeoutMS>30000{return nil,fmt.Errorf("timeout must be 100..30000 ms")}
 if e:=o.Profile.Validate();e!=nil{return nil,e}
 if isNSInventory(*o){
  ranges,e:=inventoryScanRanges(o.Ranges);if e!=nil{return nil,e}
  if o.ResumeAt>scanCount(ranges){return nil,fmt.Errorf("resume index outside inventory")}
  return ranges,nil
 }
 // Canonicalize explicit endpoints before merging. The distinct live limit
 // remains enforced by validation; duplicates never generate extra probes.
 unique:=map[string]struct{}{}
 var endpoints []string
 for _,raw:=range strings.FieldsFunc(o.Ranges,func(r rune)bool{return r==' '||r=='\t'||r=='\r'||r=='\n'||r==','}){
  ep,e:=canonicalInventoryEndpoint(raw);if e!=nil{return nil,e}
  if _,ok:=unique[ep];ok{continue}
  unique[ep]=struct{}{};endpoints=append(endpoints,ep)
 }
 ranges,e:=parseRanges(strings.Join(endpoints,"\n"));if e!=nil{return nil,e}
 if o.ResumeAt>scanCount(ranges){return nil,fmt.Errorf("resume index outside inventory")}
 return ranges,nil
}
func scanCount(ranges []interval)uint64{
 var n uint64
 for _,r:=range ranges{n+=addressCount(r).Uint64()}
 return n
}

// ScanTotal performs the exact live preflight without opening sockets.
func ScanTotal(o ScanOptions)(uint64,error){
 ranges,e:=prepareScan(&o);if e!=nil{return 0,e};return scanCount(ranges),nil
}

func Scan(ctx context.Context,o ScanOptions,protector Protector,emit func(ScanResult))error{
 ranges,e:=prepareScan(&o)
 if e!=nil{return e}
 ticker:=time.NewTicker(100*time.Millisecond)
 defer ticker.Stop()
 o.scanTicks=ticker.C
	type job struct {
		endpoint string
		index    uint64
	}
	jobs := make(chan job, o.Workers)
	var wg sync.WaitGroup
 var emitMu sync.Mutex
	for i := 0; i < o.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for target := range jobs {
				if ctx.Err() != nil {
					return
				}
				r := scanOne(ctx, o, target.endpoint, protector)
				r.Index = target.index
				emitMu.Lock()
    if ctx.Err()==nil&&emit!=nil{emit(r)}
    emitMu.Unlock()
			}
		}()
	}
	var index uint64
loop:
	for _, r := range ranges {
		for addr := r.lo; ; addr = addr.Next() {
			if ctx.Err()!=nil{break loop}
   if index < o.ResumeAt {
				index++
				if addr == r.hi {
					break
				}
				continue
			}
			select {
			case jobs <- job{net.JoinHostPort(addr.String(), r.port), index}:
			case <-ctx.Done():
				break loop
			}
			index++
			if addr == r.hi {
				break
			}
		}
	}
	close(jobs)
	wg.Wait()
	return ctx.Err()
}
func scanOne(ctx context.Context,o ScanOptions,endpoint string,protector Protector)ScanResult{
 if o.Checks==nil{o.Checks=[]string{"NS","E2E"}}
 return scanSelected(ctx,o,endpoint,protector)
}
func (r ScanResult) JSON() string { b, _ := json.Marshal(r); return string(b) }
