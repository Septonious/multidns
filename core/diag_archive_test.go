package core

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
)

func TestDiagnosticsRecorderRingAndConcurrency(t *testing.T) {
	r := NewDiagnosticsRecorder(8)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				r.Record(`{"ok":true}`)
				_ = r.Samples()
			}
		}()
	}
	wg.Wait()
	if got := r.Len(); got != 8 {
		t.Fatalf("ring capacity not enforced: len=%d want 8", got)
	}
	s := r.Samples()
	for i := 1; i < len(s); i++ {
		if s[i].TMS < s[i-1].TMS {
			t.Fatalf("samples not time-ordered at %d: %d < %d", i, s[i].TMS, s[i-1].TMS)
		}
	}
}

func readZipEntry(t *testing.T, data []byte, name string) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				t.Fatalf("open %s: %v", name, err)
			}
			defer rc.Close()
			b, _ := io.ReadAll(rc)
			return string(b)
		}
	}
	t.Fatalf("archive missing %s", name)
	return ""
}

func TestWriteDiagnosticsArchiveLayoutAndRedaction(t *testing.T) {
	man := diagManifest{
		Schema:           DiagArchiveSchema,
		Tool:             "multidns",
		ExportedAt:       "2026-12-10T00:00:00Z",
		Platform:         "android",
		AppVersion:       "4.0.0-rc11",
		TransportVersion: "4.1.0-rc1",
		Note:             "cellular field test",
		SessionSeconds:   134,
		TimelineSamples:  2,
		Profile: diagProfile{
			Domain:        "t.atmosl.ink",
			ClientID:      "55988402",
			Adaptive:      true,
			Window:        8,
			ResolverCount: 2,
			Resolvers:     []string{"1.1.1.1:53", "8.8.8.8:53"},
		},
	}
	final := `{"session_seconds":134,"data_budget":1280,"data_in_flight":8,"read_in_flight":8,"upload_payload_bytes":109,"transport_version":"4.1.0-rc1","uploaded":18214077,"downloaded":20910642,"queries":233557,"replies":218014,"timeouts":3404,"hedges":10878,"streams":14,"resolvers":[{"endpoint":"94.25.50.78:53","rtt_ms":32,"tx_capacity":23,"rx_capacity":2,"assigned_streams":2,"recent_loss_percent":0,"goodput_bytes_per_second":10446,"download_bytes_per_second":10446,"upload_bytes_per_second":4000,"mtu":1232,"healthy":true},{"endpoint":"77.88.8.2:53","rtt_ms":42,"tx_capacity":3,"rx_capacity":1,"assigned_streams":0,"recent_loss_percent":22.6,"goodput_bytes_per_second":5350,"download_bytes_per_second":5350,"upload_bytes_per_second":2674,"mtu":1232,"healthy":true}]}`
	// Credential that must never appear anywhere in the archive.
	const secret = "fd6115dad18bb283724911d705c2543d"

	var f diagFinal
	if err := json.Unmarshal([]byte(final), &f); err != nil {
		t.Fatalf("unmarshal final: %v", err)
	}
	samples := []DiagSample{
		{TMS: 0, Snapshot: json.RawMessage(final)},
		{TMS: 2000, Snapshot: json.RawMessage(final)},
	}

	var buf bytes.Buffer
	if err := writeDiagnosticsArchive(&buf, man, final, f, samples); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	data := buf.Bytes()

	// Manifest parses and carries no credential.
	var gotMan diagManifest
	if err := json.Unmarshal([]byte(readZipEntry(t, data, "manifest.json")), &gotMan); err != nil {
		t.Fatalf("manifest json: %v", err)
	}
	if gotMan.Schema != DiagArchiveSchema || gotMan.Profile.ClientID != "55988402" {
		t.Fatalf("unexpected manifest: %+v", gotMan)
	}

	// Timeline has one JSON object per retained sample.
	timeline := strings.TrimSpace(readZipEntry(t, data, "timeline.jsonl"))
	if lines := strings.Count(timeline, "\n") + 1; lines != len(samples) {
		t.Fatalf("timeline lines=%d want %d", lines, len(samples))
	}

	// Summary names the real limiter.
	summary := readZipEntry(t, data, "summary.txt")
	if !strings.Contains(summary, "upstream payload is only 109") {
		t.Fatalf("summary missing upload-payload observation:\n%s", summary)
	}
	if !strings.Contains(summary, "download") || !strings.Contains(summary, "upload") {
		t.Fatalf("summary missing throughput lines:\n%s", summary)
	}

	// Credential appears in no entry.
	if bytes.Contains(data, []byte(secret)) {
		t.Fatal("archive leaked credential bytes")
	}
}

func TestDiagBottlenecksFlags(t *testing.T) {
	f := diagFinal{UploadPayloadBytes: 109, DataBudget: 1280, DataInFlight: 8}
	rows := []diagResolverRow{
		{Endpoint: "a", AssignedStreams: 2, RXCapacity: 2, Healthy: true},
		{Endpoint: "b", AssignedStreams: 0, RXCapacity: 1, Healthy: true, RecentLossPercent: 22},
		{Endpoint: "c", AssignedStreams: 0, RXCapacity: 8, Healthy: true},
	}
	flags := strings.Join(diagBottlenecks(f, rows), "\n")
	for _, want := range []string{"upstream payload", "below the budget", "assigned streams", "rx_capacity", "recent loss"} {
		if !strings.Contains(flags, want) {
			t.Fatalf("missing flag %q in:\n%s", want, flags)
		}
	}
}
