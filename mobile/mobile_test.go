package mobile

import (
	"encoding/json"
	"github.com/Septonious/multidns/core"
	"net"
	"testing"
	"time"
)

func TestStopCancelsPendingStartup(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		t.Run(map[bool]string{false: "probe", true: "discovery"}[automatic], func(t *testing.T) {
			packet, err := net.ListenPacket("udp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer packet.Close()
			received := make(chan struct{}, 1)
			go func() {
				b := make([]byte, 4096)
				for {
					if _, _, err := packet.ReadFrom(b); err != nil {
						return
					}
					select {
					case received <- struct{}{}:
					default:
					}
				}
			}()
			profile, _ := json.Marshal(core.Profile{Domain: "t.test", ProtocolVersion: 4, ClientID: "12345678", Key: "00112233445566778899aabbccddeeff", Groups: []core.Group{{Resolvers: []string{packet.LocalAddr().String()}}}, Automatic: automatic, TimeoutMS: 30000})
			engine := NewEngine()
			done := make(chan error, 1)
			go func() { done <- engine.Start(string(profile), 0, nil) }()
			select {
			case <-received:
			case <-time.After(2 * time.Second):
				t.Fatal("startup didn't send probe")
			}
			responsive := make(chan struct{})
			go func() { engine.Stats(); engine.Stop(); close(responsive) }()
			select {
			case <-responsive:
			case <-time.After(250 * time.Millisecond):
				t.Fatal("Stats/Stop blocked behind startup")
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("canceled startup succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("startup ignored cancellation")
			}
			if engine.Stats() != "{}" {
				t.Fatal("canceled engine published a client")
			}
			if err := engine.Start(string(profile), 0, nil); err == nil {
				t.Fatal("late startup resurrected a stopped engine")
			}
		})
	}
}

func TestMobileProfileContract(t *testing.T) {
	p, err := mobileProfile(`{"domain":"t.test","protocol_version":4,"client_id":"12345678","key":"00112233445566778899aabbccddeeff","window":99,"latency_target_ms":-10,"resolver_settings":{"invalid":{"mtu":1}},"groups":[{"resolvers":["127.0.0.1"]}]}`)
	if err != nil || !p.Adaptive || p.Window != 8 || len(p.ResolverSettings) != 0 {
		t.Fatal("stale settings affected mobile profile", err)
	}
	if Validate(`{"domain":"t.test","key":"legacy-control-key","protocol_version":1,"groups":[{"resolvers":["127.0.0.1"]}]}`) == nil {
		t.Fatal("mobile accepted V1")
	}
	if Validate(`{"domain":"t.test","protocol_version":4,"client_id":"12345678","key":"00112233445566778899aabbccddeeff","obfuscation":"xor","groups":[{"resolvers":["127.0.0.1"]}]}`) == nil {
		t.Fatal("active legacy option accepted by mobile")
	}
}

type latencyEvents struct{}

func (latencyEvents) OnEvent(string) {}

func TestStopCancelsLatencyTest(t *testing.T) {
	packet, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer packet.Close()
	seen := make(chan struct{})
	go func() { b := make([]byte, 4096); packet.ReadFrom(b); close(seen) }()
	profile, _ := json.Marshal(core.Profile{Domain: "t.test", ProtocolVersion: 4, ClientID: "12345678", Key: "00112233445566778899aabbccddeeff", Groups: []core.Group{{Resolvers: []string{packet.LocalAddr().String()}}}, TimeoutMS: 30000})
	engine := NewEngine()
	done := make(chan error, 1)
	go func() { done <- engine.TestLatency(string(profile), latencyEvents{}) }()
	select {
	case <-seen:
	case <-time.After(2 * time.Second):
		t.Fatal("test did not start")
	}
	engine.Stop()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled latency test reported success")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("latency test ignored cancellation")
	}
}

func TestRev4GroupMigrationAndLink(t *testing.T) {
	p, err := mobileProfile(`{"protocol_version":4,"domain":"t.test","client_id":"12345678","key":"00112233445566778899aabbccddeeff","group_count":1,"group_size":1,"automatic_groups":false,"groups":[{"resolvers":["192.0.2.1","2001:db8::1"]}],"resolver_pool":["192.0.2.1:53","[2001:0db8::1]:53","192.0.2.1:5353"]}`)
	if err != nil || !p.Automatic || p.GroupCount != 2 || len(p.Pool) != 3 {
		t.Fatal("wrong resolver pool", err)
	}
	link, err := core.BuildImportLink(p)
	if err != nil {
		t.Fatal(err)
	}
	data, err := ProfileFromLink(link)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal([]byte(data), &fields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"groups", "group_size", "group_count", "automatic_groups"} {
		if _, ok := fields[field]; ok {
			t.Errorf("link retained %s", field)
		}
	}
	if string(fields["resolver_pool"]) != `["192.0.2.1:53","[2001:db8::1]:53","192.0.2.1:5353"]` || Validate(data) != nil {
		t.Fatal("link lost resolver addresses")
	}
}

func TestThroughputLimitsBeforeAndAfterConnect(t *testing.T) {
	e := NewEngine()
	if err := e.SetThroughputLimits(9, 11); err != nil {
		t.Fatal(err)
	}
	if e.SetThroughputLimits(2, 101) == nil || e.downloadMbps != 9 || e.uploadMbps != 11 {
		t.Fatal("settings changed after invalid input")
	}
	c, err := core.NewClient(core.Profile{Domain: "t.test", ProtocolVersion: 4, ClientID: "12345678", Key: "00112233445566778899aabbccddeeff", Groups: []core.Group{{Resolvers: []string{"127.0.0.1:53"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	e.client = c
	if err = e.SetThroughputLimits(3, 17); err != nil {
		t.Fatal(err)
	}
	var limits struct {
		Down int `json:"download_limit_mbps"`
		Up   int `json:"upload_limit_mbps"`
	}
	if json.Unmarshal([]byte(c.StatsJSON()), &limits) != nil || limits.Down != 3 || limits.Up != 17 {
		t.Fatal("live limits not applied", limits)
	}
}
