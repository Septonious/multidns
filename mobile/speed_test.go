package mobile

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Septonious/multidns/core"
)

func TestSpeedTestLifecycleAndDiagnostics(t *testing.T) {
	e := NewEngine()
	if e.StartSpeedTest("upload") == nil {
		t.Fatal("offline test started")
	}
	socket, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	// Never answer the local probe. This fixture must never reach the Internet.
	c, err := core.NewClient(core.Profile{Domain: "t.test", Key: "0123456789abcdef", Groups: []core.Group{{Resolvers: []string{socket.LocalAddr().String()}}}, TimeoutMS: 30000}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.client = c
	defer e.Stop()
	if e.StartSpeedTest("both") == nil {
		t.Fatal("unknown direction")
	}
	e.speed.Download = &core.SpeedTestResult{State: "done", Direction: "download", Mbps: 7.25}
	for i, interrupt := range []func(){e.CancelSpeedTest, e.NetworkChanged, func() { e.SetNetworkType("wifi") }} {
		if i == 1 {
			e.SetDiagnostics(true)
		}
		if err := e.StartSpeedTest("upload"); err != nil {
			t.Fatal(err)
		}
		if e.StartSpeedTest("download") == nil {
			t.Fatal("overlapping tests")
		}
		if !strings.Contains(e.SpeedTestStatus(), `"active":`) {
			t.Fatal(e.SpeedTestStatus())
		}
		interrupt()
		until := time.Now().Add(time.Second)
		for strings.Contains(e.SpeedTestStatus(), `"active":`) && time.Now().Before(until) {
			time.Sleep(time.Millisecond)
		}
		var status speedState
		if err := json.Unmarshal([]byte(e.SpeedTestStatus()), &status); err != nil || status.Active != nil || status.Download == nil || status.Download.Mbps != 7.25 || status.Upload != nil || status.Message == "" {
			t.Fatal("lost prior result or incomplete cancellation", e.SpeedTestStatus())
		}
		buf, err := e.ExportDiagnosticsBytes("fixture", "keep note")
		if err != nil {
			t.Fatal(err)
		}
		archive, err := zip.NewReader(bytes.NewReader(buf), int64(len(buf)))
		if err != nil {
			t.Fatal(err)
		}
		f, err := archive.Open("manifest.json")
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			Note  string
			Tests []core.SpeedTestResult `json:"speed_tests"`
		}
		err = json.NewDecoder(f).Decode(&m)
		f.Close()
		if err != nil || len(m.Tests) != i || m.Note != "keep note" {
			t.Fatal(m, err)
		}
		for _, r := range m.Tests {
			if r.State != "stopped" || r.Mbps != 0 {
				t.Fatal(r)
			}
		}
	}
	if err := e.StartSpeedTest("upload"); err != nil {
		t.Fatal(err)
	}
	e.Stop()
	if e.StartSpeedTest("download") == nil {
		t.Fatal("revived stopped engine")
	}
}
