package core

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestScannerMixedRangesAndLargeTargetFile(t *testing.T) {
	p, _ := testProfile(t)
	var input strings.Builder
	for i := 0; i < 2048; i++ {
		fmt.Fprintf(&input, "198.18.%d.%d\n", i/256, i%256)
	}
	input.WriteString("198.18.0.0/21, 2001:db8::/120 ; 192.0.2.1–192.0.2.3")
	options := ScanOptions{Workers: 4, TimeoutMS: 100, Profile: Profile{Domain: p.Domain, Key: p.Key}}
	ranges, err := prepareScanTargets(context.Background(), &options, strings.NewReader(input.String()))
	if err != nil {
		t.Fatal(err)
	}
	if n := scanCount(ranges); n != 2307 {
		t.Fatalf("distinct addresses: %d", n)
	}
}

func TestScannerSeeksAndAuthenticatesTCPFallback(t *testing.T) {
	p, server := testProfile(t)
	endpoint := dualDNS(t, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
		if _, udp := w.RemoteAddr().(*net.UDPAddr); !udp {
			server.ServeDNS(w, m)
		}
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	const count = 1 << 29
	large := interval{
		lo: netip.MustParseAddr("0.0.0.0"),
		hi: netip.MustParseAddr("31.255.255.255"),
	}
	if addr, left := seekScanRange(large, count-1); addr != large.hi || left != 0 {
		t.Fatalf("offset within range: %v/%d", addr, left)
	}
	if addr, left := seekScanRange(large, count+1); addr.IsValid() || left != 1 {
		t.Fatalf("offset across range: %v/%d", addr, left)
	}
	index := uint64(0)
	input := endpoint
	var results []ScanResult
	err := ScanTargets(ctx, ScanOptions{ResumeAt: index, Workers: 4, TimeoutMS: 100, Profile: p},
		strings.NewReader(input), nil, func(r ScanResult) { results = append(results, r) })
	if err != nil || len(results) != 1 || results[0].Index != index ||
		!results[0].Tunnel || results[0].Transport != "tcp" {
		t.Fatalf("resume or TCP probe failed: %v, %+v", err, results)
	}
	p.Key = "wrong-key-for-scan-test"
	result := scanE2E(ctx, ScanOptions{TimeoutMS: 100, Profile: p}, endpoint, nil)
	if result.Tunnel {
		t.Fatal("wrong key verified as reachable")
	}
}

func TestScannerCancellationDoesNotWaitForUDPTimeout(t *testing.T) {
	p, _ := testProfile(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	received := make(chan struct{}, 1)
	endpoint := testDNS(t, dns.HandlerFunc(func(dns.ResponseWriter, *dns.Msg) {
		select {
		case received <- struct{}{}:
		default:
		}
	}))
	done := make(chan error, 1)
	go func() {
		done <- Scan(ctx, ScanOptions{Workers: 1, TimeoutMS: 30000, Ranges: endpoint, Profile: p},
			nil, func(ScanResult) { t.Error("canceled scan emitted a result") })
	}()
	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("scan never sent a probe")
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("scan waited for UDP timeout")
	}
}
