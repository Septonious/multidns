package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

type ScanOptions struct {
	ResumeAt       uint64   `json:"resume_at"`
	Ranges         string   `json:"ranges"`
	Workers        int      `json:"workers"`
	TimeoutMS      int      `json:"timeout_ms"`
	Profile        Profile  `json:"profile"`
	NSZone         string   `json:"ns_zone"`
	Checks         []string `json:"checks,omitempty"`
	DiagnosticZone string   `json:"diagnostic_zone,omitempty"`
	scanTicks      <-chan time.Time
}
type ScanResult struct {
	Capabilities map[string]CapabilityResult `json:"capabilities,omitempty"`
	UDP          bool                        `json:"udp,omitempty"`
	TCP          bool                        `json:"tcp,omitempty"`
	Transport    string                      `json:"transport,omitempty"`
	Index        uint64                      `json:"index"`
	Endpoint     string                      `json:"endpoint"`
	Responding   bool                        `json:"responding"`
	TXT          bool                        `json:"txt"`
	NS           bool                        `json:"ns_a"`
	Tunnel       bool                        `json:"tunnel"`
	RTTMS        int64                       `json:"rtt_ms"`
	Error        string                      `json:"error,omitempty"`
}
type interval struct {
	lo, hi netip.Addr
	port   string
}

type targetSeparators struct{ io.Reader }

func (r targetSeparators) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	for i, value := range b[:n] {
		if value == ',' || value == ';' {
			b[i] = ' '
		}
	}
	return n, err
}

// Read target tokens without loading or expanding the entire address list.
func parseRanges(input string) ([]interval, error) {
	return readRanges(context.Background(), strings.NewReader(input), false)
}

func readRanges(ctx context.Context, input io.Reader, explicitOnly bool) ([]interval, error) {
	scanner := bufio.NewScanner(targetSeparators{input})
	scanner.Split(bufio.ScanWords)
	out := []interval{}
	for ctx.Err() == nil && scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s := scanner.Text()
		if explicitOnly {
			if _, err := canonicalInventoryEndpoint(s); err != nil {
				return nil, fmt.Errorf("fixture checks require explicit IP endpoints: %w", err)
			}
		}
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
		} else if pair := strings.Split(strings.ReplaceAll(s, "–", "-"), "-"); len(pair) == 2 {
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
		if !lo.IsValid() || !hi.IsValid() {
			return nil, fmt.Errorf("invalid range %s", s)
		}
		if lo.Zone() != "" || hi.Zone() != "" {
			return nil, fmt.Errorf("scoped addresses are not supported: %s", s)
		}
		if lo.Is4In6() && hi.Is4In6() {
			lo = lo.Unmap()
			hi = hi.Unmap()
		}
		if lo.BitLen() != hi.BitLen() || lo.Compare(hi) > 0 {
			return nil, fmt.Errorf("invalid range %s", s)
		}
		out = append(out, interval{lo, hi, port})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := scanner.Err(); err != nil {
		return nil, err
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
	merged := out[:0]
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

// ValidateScan performs preflight without opening sockets.
func ValidateScan(o ScanOptions) error {
	_, err := prepareScan(&o)
	return err
}

func prepareScan(o *ScanOptions) ([]interval, error) {
	return prepareScanTargets(context.Background(), o, strings.NewReader(o.Ranges))
}

func prepareScanTargets(ctx context.Context, o *ScanOptions, input io.Reader) ([]interval, error) {
	if o.Checks == nil {
		o.Checks = []string{"E2E"}
	}
	if o.Workers < 1 || o.Workers > 4 {
		return nil, fmt.Errorf("workers must be 1..4")
	}
	if o.TimeoutMS < 100 || o.TimeoutMS > 30000 {
		return nil, fmt.Errorf("timeout must be 100..30000 ms")
	}
	if err := validateScanChecks(*o); err != nil {
		return nil, err
	}
	o.Profile = Profile{
		Domain: o.Profile.Domain, Key: o.Profile.Key, ClientID:o.Profile.ClientID, ProtocolVersion:o.Profile.ProtocolVersion,
		Groups: []Group{{Resolvers: []string{"127.0.0.1"}}},
	}
	if err := o.Profile.Validate(); err != nil {
		return nil, err
	}
	ranges, err := readRanges(ctx, input, detailedScan(*o))
	if err != nil {
		return nil, err
	}
	total := scanCount(ranges)
	if o.ResumeAt > total {
		return nil, fmt.Errorf("resume index outside target list")
	}
	if isNSInventory(*o) && total > maxInventoryAddresses {
		return nil, fmt.Errorf("NS inventory supports up to %d distinct addresses per scan", maxInventoryAddresses)
	}
	if detailedScan(*o) && total > 100 {
		return nil, fmt.Errorf("detailed scan supports up to 100 explicit endpoints")
	}
	return ranges, nil
}

// Seek by address arithmetic so resuming does not walk skipped endpoints.
func seekScanRange(r interval, skip uint64) (netip.Addr, uint64) {
	if skip == 0 {
		return r.lo, 0
	}
	lo := new(big.Int).SetBytes(r.lo.AsSlice())
	hi := new(big.Int).SetBytes(r.hi.AsSlice())
	start := new(big.Int).Add(lo, new(big.Int).SetUint64(skip))
	if start.Cmp(hi) > 0 {
		return netip.Addr{}, skip - (hi.Sub(hi, lo).Uint64() + 1)
	}
	addr, _ := netip.AddrFromSlice(start.FillBytes(make([]byte, r.lo.BitLen()/8)))
	return addr, 0
}

func scanCount(ranges []interval) uint64 {
	var total uint64
	for _, r := range ranges {
		n := addressCount(r)
		if !n.IsUint64() || n.Uint64() > ^uint64(0)-total {
			return ^uint64(0)
		}
		total += n.Uint64()
	}
	return total
}

func ScanTotal(o ScanOptions) (uint64, error) {
	ranges, err := prepareScan(&o)
	if err != nil {
		return 0, err
	}
	return scanCount(ranges), nil
}

func Scan(ctx context.Context, o ScanOptions, protector Protector, emit func(ScanResult)) error {
	return ScanTargets(ctx, o, strings.NewReader(o.Ranges), protector, emit)
}

// ScanTargets accepts arbitrarily many ranges; memory scales with the number
// of ranges, not their addresses. Callbacks arrive in normalized target order
// so a saved index never skips an unfinished probe.
func ScanTargets(ctx context.Context, o ScanOptions, input io.Reader, protector Protector, emit func(ScanResult)) error {
	ranges, err := prepareScanTargets(ctx, &o, input)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	o.scanTicks = ticker.C

	type job struct {
		index    uint64
		endpoint string
	}
	jobs := make(chan job)
	results := make(chan ScanResult, o.Workers)
	// Bound the lookahead even when one early target takes longer than its peers.
	credits := make(chan struct{}, 4*o.Workers)
	var wg sync.WaitGroup
	for i := 0; i < o.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					return
				}
				r := scanOne(ctx, o, j.endpoint, protector)
				r.Index = j.index
				select {
				case results <- r:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()
	producerErr := make(chan error, 1)
	go func() {
		defer close(jobs)
		index, skip := o.ResumeAt, o.ResumeAt
		for _, r := range ranges {
			addr, remaining := seekScanRange(r, skip)
			skip = remaining
			if !addr.IsValid() {
				continue
			}
			for {
				if index == ^uint64(0) {
					producerErr <- fmt.Errorf("scan index is too large; split this address space into smaller ranges")
					return
				}
				select {
				case credits <- struct{}{}:
				case <-ctx.Done():
					producerErr <- ctx.Err()
					return
				}
				select {
				case jobs <- job{index, net.JoinHostPort(addr.String(), r.port)}:
				case <-ctx.Done():
					producerErr <- ctx.Err()
					return
				}
				index++
				if addr == r.hi {
					break
				}
				addr = addr.Next()
			}
		}
		producerErr <- ctx.Err()
	}()
	pending := make(map[uint64]ScanResult)
	next := o.ResumeAt
	for result := range results {
		if ctx.Err() != nil {
			continue
		}
		pending[result.Index] = result
		for r, ok := pending[next]; ok && ctx.Err() == nil; r, ok = pending[next] {
			if emit != nil {
				emit(r)
			}
			delete(pending, next)
			next++
			<-credits
		}
	}
	if err := <-producerErr; err != nil {
		return err
	}
	return ctx.Err()
}
func scanOne(ctx context.Context, o ScanOptions, endpoint string, protector Protector) ScanResult {
	if o.Checks == nil || len(o.Checks) == 1 && o.Checks[0] == "E2E" {
		return scanE2E(ctx, o, endpoint, protector)
	}
	return scanSelected(ctx, o, endpoint, protector)
}
func (r ScanResult) JSON() string { b, _ := json.Marshal(r); return string(b) }
