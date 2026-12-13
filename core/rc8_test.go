package core

import (
	"encoding/json"
	"testing"
	"time"
)

func TestRev4SelectablePacing(t *testing.T) {
	now := time.Unix(1, 0)
	for _, mbps := range []int{1, 2, 7, 15, 30, 100} {
		var p directionPacer
		p.setLimit(now, mbps)
		var sent int
		for ms := range 1000 {
			t1 := now.Add(time.Duration(ms) * time.Millisecond)
			for p.wait(t1, chunkSize, true) == 0 {
				p.bytes -= chunkSize
				sent += chunkSize
			}
			if p.wait(t1, chunkSize, false) != 0 {
				t.Fatal("no room for foreground", mbps)
			}
		}
		target := mbps * bytesPerMbps
		if sent < target*99/100 || sent > target+int(p.burst()) {
			t.Fatalf("%d Mbps allowed %d bytes", mbps, sent)
		}
		// Changing a limit repeatedly must not mint new credit.
		p.bytes = 0
		for _, rate := range []int{mbps, 1, 100, 15} {
			p.setLimit(p.at, rate)
			if p.wait(p.at, 1, false) == 0 {
				t.Fatal("new burst on settings change")
			}
		}
	}
}

func TestRev4LimitChangesAndHandover(t *testing.T) {
	c, err := NewClient(rev4TestProfile("127.0.0.1:53"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	check := func(down, up int) {
		t.Helper()
		var v map[string]any
		if err := json.Unmarshal([]byte(c.StatsJSON()), &v); err != nil {
			t.Fatal(err)
		}
		legacy, ok := v["direction_limit_mbps"]
		if v["download_limit_mbps"] != float64(down) || v["upload_limit_mbps"] != float64(up) ||
			ok != (down == up) || (ok && legacy != float64(up)) || c.delivery.limit() != down {
			t.Fatal("incorrect limits", v["download_limit_mbps"], v["upload_limit_mbps"], legacy, c.delivery.limit())
		}
	}
	check(15, 15)
	if err := c.SetThroughputLimits(20, 1); err != nil {
		t.Fatal(err)
	}
	for _, limits := range [][2]int{{0, 15}, {10, -1}, {101, 20}, {8, 101}} {
		if c.SetThroughputLimits(limits[0], limits[1]) == nil {
			t.Fatal("invalid limit accepted", limits)
		}
		check(20, 1)
	}
	c.ResetSockets()
	check(20, 1)
	if c.speedTestTimeout("upload", 16_000_000) <= 128*time.Second || c.speedTestTimeout("download", 16_000_000) != 60*time.Second {
		t.Fatal("incorrect speed test deadline")
	}
	if err := c.SetThroughputLimits(100, 100); err != nil {
		t.Fatal(err)
	}
	check(100, 100)
}

func TestProgressWindowNeedsBothDirections(t *testing.T) {
	var p progressWindow
	for i := range 6 {
		p.delivered(96, 768, 0)
		if p.bound(64) != 64 {
			t.Fatal("read-only traffic curtailed")
		}
		p.delivered(384, 768, uint32(i+1))
	}
	for j := uint32(7); j <= 9; j++ {
		p.delivered(96, 768, j)
		if j < 9 && p.bound(64) != 64 {
			t.Fatal("isolated small response curtailed")
		}
	}
	if p.bound(64) != 2 || p.bound(1) != 1 {
		t.Fatal("excess read-ahead during sustained feedback")
	}
	p.delivered(96, 768, 9)
	if p.bound(64) != 64 {
		t.Fatal("read-only mode did not recover")
	}
	for j := uint32(10); j <= 12; j++ {
		p.delivered(96, 768, j)
	}
	p.delivered(384, 768, 13)
	if p.bound(64) != 64 {
		t.Fatal("substantial download must restore window")
	}
}

func TestTransportTimeline(t *testing.T) {
	c, err := NewClient(rev4TestProfile("127.0.0.1:53"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := NewDiagnosticsRecorder(2)
	c.SetDiagnostics(false)
	r.RecordTransport(c)
	if len(r.ExportSamples(c)) != 0 {
		t.Fatal("sampled while disabled")
	}
	c.SetDiagnostics(true)
	if err := c.SetThroughputLimits(3, 8); err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		c.uploaded.Add(1)
		r.RecordTransport(c)
		if i == 0 {
			snapshots := r.ExportSamples(c)
			if len(snapshots) != 1 || len(snapshots[0].Transport) != 1 || r.Len() != 0 {
				t.Fatal("partial export changed recorder")
			}
		}
	}
	r.Record(c.StatsJSON())
	r.RecordTransport(c)
	v := r.ExportSamples(c)
	if len(v) != 2 || len(v[0].Transport) != 8 || len(v[1].Transport) != 1 {
		t.Fatal("incorrect sample counts")
	}
	first, last := v[0].Transport[0], v[1].Transport[0]
	if first.DownloadLimit != 3 || first.UploadLimit != 8 || first.Uploaded != 1 || last.Uploaded != 12 || first.SessionMS > last.SessionMS {
		t.Fatal(first, last)
	}
	r.Record(c.StatsJSON())
	r.RecordTransport(c)
	if len(r.ExportSamples(c)) != 2 || len(r.Samples()[0].Transport) != 8 {
		t.Fatal("retention bound or full history changed")
	}
}
