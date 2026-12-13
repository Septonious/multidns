package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestRev4InputAlwaysPairsWholePool(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 42, 99, 100, 101} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			p := rev4TestProfile()
			p.Automatic, p.Adaptive = false, false
			p.GroupSize, p.GroupCount = 1, 5
			for i := 1; i <= n; i++ {
				addr := fmt.Sprintf("192.0.2.%d", i)
				if i%2 == 1 {
					p.Groups = append(p.Groups, Group{Resolvers: []string{addr}})
				}
				p.Pool = append(p.Pool, addr+":53")
			}
			data, _ := json.Marshal(p)
			got, err := ParseProfile(string(data))
			if n == 0 || n > 100 {
				if err == nil {
					t.Fatalf("accepted %d addresses", n)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !got.Automatic || !got.Adaptive || got.GroupCount != (n+1)/2 || got.GroupSize != 2 || len(got.ResolverPool()) != n {
				t.Fatal("wrong automatic pool size")
			}
			var healthy []ResolverHealth
			for i, addr := range got.ResolverPool() {
				healthy = append(healthy, ResolverHealth{Endpoint: addr, Healthy: true, RTTMS: float64(i + 1)})
			}
			groups, spares := FormGroups(healthy, got.GroupSize, got.GroupCount)
			if len(groups) != (n+1)/2 || len(spares) != 0 || len(groups[len(groups)-1].Resolvers) != 2-n%2 {
				t.Fatal("wrong pair count or missing last resolver")
			}
			link, err := BuildImportLink(got)
			if err != nil {
				t.Fatal(err)
			}
			imported, err := ParseImportLink(link)
			if err != nil || !imported.Automatic || imported.GroupCount != got.GroupCount || !slices.Equal(imported.Pool, got.Pool) {
				t.Fatal("import lost pool or changed order", err)
			}
		})
	}
}

func TestRev4StartupDoesNotWaitForStraggler(t *testing.T) {
	server := rev4TestServer(t)
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	slow := testDNS(t, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		server.ServeDNS(w, m)
	}))
	fast := testDNS(t, server)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	p := rev4TestProfile(slow, fast)
	if err := p.validateInput(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := NewClientContext(ctx, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("no concurrent discovery")
	}
	if err = c.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	if got := c.groupsSnapshot(); len(got) != 1 || !slices.Equal(got[0].Resolvers, []string{fast}) || c.sweepUS.Load() != 0 {
		t.Fatal("startup waited for the sweep or used an unchecked socket")
	}
	close(release)
	for c.sweepUS.Load() == 0 || len(c.groupsSnapshot()[0].Resolvers) != 2 {
		select {
		case <-ctx.Done():
			t.Fatal("late resolver was not incorporated")
		case <-time.After(time.Millisecond):
		}
	}
	if c.firstPathUS.Load() == 0 || c.connectedUS.Load() < c.firstPathUS.Load() || c.connectedUS.Load() > c.sweepUS.Load() {
		t.Fatal("invalid startup timing")
	}
}

func TestRev4HandshakeDelayedFallbackUsesSameHello(t *testing.T) {
	server := rev4TestServer(t)
	primary := make(chan string, 1)
	backup := make(chan string, 1)
	slow := testDNS(t, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
		select {
		case primary <- m.Question[0].Name:
		default:
		}
		// No reply. The client must be ready before the primary timeout.
	}))
	fast := testDNS(t, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
		select {
		case backup <- m.Question[0].Name:
		default:
		}
		server.ServeDNS(w, m)
	}))
	c, err := NewClient(rev4TestProfile(slow, fast), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 550*time.Millisecond)
	defer cancel()
	if _, err = c.ensureRev4(ctx); err != nil {
		t.Fatal(err)
	}
	if len(primary) != 1 || len(backup) != 1 || <-primary != <-backup {
		t.Fatal("different hello or missing fallback")
	}
}

func TestRev4AutomaticDiscoveryPairsEntirePool(t *testing.T) {
	server := rev4TestServer(t)
	paths := make([]string, 42)
	for i := range paths {
		paths[i] = testDNS(t, server)
	}
	p := rev4TestProfile(paths...)
	if err := p.validateInput(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := NewClientContext(ctx, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	for {
		groups := c.groupsSnapshot()
		var members []string
		for _, g := range groups {
			members = append(members, g.Resolvers...)
		}
		if c.sweepUS.Load() != 0 && len(members) == len(paths) {
			for _, g := range groups {
				if len(g.Resolvers) != 2 {
					t.Fatalf("unexpected group size %d", len(g.Resolvers))
				}
			}
			slices.Sort(members)
			slices.Sort(paths)
			if !slices.Equal(paths, members) {
				t.Fatal("automatic grouping changed pool membership")
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("only %d of %d resolvers joined", len(members), len(paths))
		case <-time.After(time.Millisecond):
		}
	}
}
