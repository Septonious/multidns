package core

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// DiagArchiveSchema is the manifest schema version for exported diagnostics
// archives. Bump it when the file layout or manifest fields change so an
// offline analyzer can branch on the format.
const DiagArchiveSchema = 2

// DiagSample is one timestamped diagnostics snapshot. Snapshot holds the raw
// StatsJSON captured at TMS milliseconds into the recording.
type DiagSample struct {
	TMS       int64             `json:"t_ms"`
	Snapshot  json.RawMessage   `json:"snapshot"`
	Transport []TransportSample `json:"transport,omitempty"`
}

// DiagnosticsRecorder keeps a bounded, time-ordered ring of StatsJSON snapshots
// so an export can show how per-resolver capacity, loss and throughput evolved
// across a session rather than a single final frame. It is safe for concurrent
// use: one sampler goroutine records while an exporter reads.
type DiagnosticsRecorder struct {
	mu      sync.Mutex
	start   time.Time
	limit   int
	samples []DiagSample
	pending []TransportSample
}

// NewDiagnosticsRecorder returns a recorder that retains at most capacity
// snapshots (oldest dropped first). A capacity below one is treated as one.
func NewDiagnosticsRecorder(capacity int) *DiagnosticsRecorder {
	if capacity < 1 {
		capacity = 1
	}
	return &DiagnosticsRecorder{start: time.Now(), limit: capacity}
}

// Record appends a snapshot stamped with the elapsed time since the recorder
// was created, trimming the oldest sample when the ring is full.
func (r *DiagnosticsRecorder) Record(snapshot string) {
	if r == nil || snapshot == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.samples = append(r.samples, DiagSample{TMS: time.Since(r.start).Milliseconds(), Snapshot: json.RawMessage(snapshot), Transport: r.pending})
	r.pending = nil
	if len(r.samples) > r.limit {
		r.samples = append(r.samples[:0], r.samples[len(r.samples)-r.limit:]...)
	}
}

// Samples returns a copy of the retained snapshots in record order.
func (r *DiagnosticsRecorder) Samples() []DiagSample {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]DiagSample(nil), r.samples...)
}

// Len reports how many snapshots are currently retained.
func (r *DiagnosticsRecorder) Len() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.samples)
}

type diagProfile struct {
	Domain        string   `json:"domain"`
	ClientID      string   `json:"client_id"`
	Name          string   `json:"name,omitempty"`
	Bearer        string   `json:"bearer"`
	Adaptive      bool     `json:"adaptive"`
	Window        int      `json:"window"`
	ResolverCount int      `json:"resolver_count"`
	Resolvers     []string `json:"resolvers"`
}

type diagManifest struct {
	SpeedTests       []SpeedTestResult `json:"speed_tests,omitempty"`
	Schema           int               `json:"schema_version"`
	Tool             string            `json:"tool"`
	ExportedAt       string            `json:"exported_at"`
	Platform         string            `json:"platform,omitempty"`
	AppVersion       string            `json:"app_version,omitempty"`
	TransportVersion string            `json:"transport_version"`
	Note             string            `json:"note,omitempty"`
	SessionSeconds   float64           `json:"session_seconds"`
	TimelineSamples  int               `json:"timeline_samples"`
	Profile          diagProfile       `json:"profile"`
}

// WriteDiagnosticsArchive writes a self-contained diagnostics archive (a ZIP)
// to w: a manifest, the recorded timeline, the final snapshot and a
// human-readable summary. The user credential is never included — neither the
// manifest nor any snapshot serializes Profile.Key. samples may be nil, in
// which case only the final frame is written.
func (c *Client) WriteDiagnosticsArchive(w io.Writer, platform, appVersion, note string, samples []DiagSample, tests ...SpeedTestResult) error {
	final := c.StatsJSON()
	var f diagFinal
	_ = json.Unmarshal([]byte(final), &f)

	resolvers := c.Profile.ResolverPool()
	man := diagManifest{
		SpeedTests:       tests,
		Schema:           DiagArchiveSchema,
		Tool:             "multidns",
		ExportedAt:       time.Now().UTC().Format(time.RFC3339),
		Platform:         platform,
		AppVersion:       appVersion,
		TransportVersion: c.transportVersion(),
		Note:             note,
		SessionSeconds:   f.SessionSeconds,
		TimelineSamples:  len(samples),
		Profile: diagProfile{
			Domain:        c.Profile.Domain,
			ClientID:      c.Profile.ClientID,
			Name:          c.Profile.Name,
			Bearer:        c.BearerName(),
			Adaptive:      c.Profile.Adaptive,
			Window:        c.Profile.Window,
			ResolverCount: len(resolvers),
			Resolvers:     resolvers,
		},
	}

	return writeDiagnosticsArchive(w, man, final, f, samples)
}

// writeDiagnosticsArchive assembles the ZIP from already-built pieces. It is
// separated from the Client method so the archive layout can be exercised in
// tests without a live session.
func writeDiagnosticsArchive(w io.Writer, man diagManifest, final string, f diagFinal, samples []DiagSample) error {
	zw := zip.NewWriter(w)
	if err := writeZipJSON(zw, "manifest.json", man); err != nil {
		return err
	}
	tl, err := zw.Create("timeline.jsonl")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(tl)
	for _, s := range samples {
		if err := enc.Encode(s); err != nil {
			return err
		}
	}
	if err := writeZipBytes(zw, "final.json", []byte(final)); err != nil {
		return err
	}
	if err := writeZipBytes(zw, "summary.txt", []byte(buildDiagSummary(man, f))); err != nil {
		return err
	}
	return zw.Close()
}

func writeZipJSON(zw *zip.Writer, name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeZipBytes(zw, name, b)
}

func writeZipBytes(zw *zip.Writer, name string, b []byte) error {
	f, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return err
}

type diagResolverRow struct {
	Endpoint          string  `json:"endpoint"`
	RTTMS             float64 `json:"rtt_ms"`
	MinRTTMS          float64 `json:"min_rtt_ms"`
	TXCapacity        int     `json:"tx_capacity"`
	RXCapacity        int     `json:"rx_capacity"`
	AssignedStreams   int     `json:"assigned_streams"`
	RecentLossPercent float64 `json:"recent_loss_percent"`
	Goodput           float64 `json:"goodput_bytes_per_second"`
	UploadBPS         float64 `json:"upload_bytes_per_second"`
	DownloadBPS       float64 `json:"download_bytes_per_second"`
	MTU               int     `json:"mtu"`
	Healthy           bool    `json:"healthy"`
}

type diagFinal struct {
	DownloadLimitMbps  int               `json:"download_limit_mbps"`
	UploadLimitMbps    int               `json:"upload_limit_mbps"`
	SessionSeconds     float64           `json:"session_seconds"`
	DataBudget         int               `json:"data_budget"`
	DataInFlight       int               `json:"data_in_flight"`
	ReadInFlight       int               `json:"read_in_flight"`
	UploadPayloadBytes int               `json:"upload_payload_bytes"`
	TransportVersion   string            `json:"transport_version"`
	Uploaded           uint64            `json:"uploaded"`
	Downloaded         uint64            `json:"downloaded"`
	Queries            uint64            `json:"queries"`
	Replies            uint64            `json:"replies"`
	Timeouts           uint64            `json:"timeouts"`
	Hedges             uint64            `json:"hedges"`
	Streams            int64             `json:"streams"`
	Resolvers          []diagResolverRow `json:"resolvers"`
}

func mbps(bytes uint64, seconds float64) float64 {
	if seconds <= 0 {
		return 0
	}
	return float64(bytes) * 8 / seconds / 1e6
}

func buildDiagSummary(man diagManifest, f diagFinal) string {
	var b strings.Builder
	fmt.Fprintf(&b, "MultiDNS diagnostics summary\n")
	fmt.Fprintf(&b, "============================\n")
	fmt.Fprintf(&b, "exported         %s\n", man.ExportedAt)
	fmt.Fprintf(&b, "platform         %s %s\n", man.Platform, man.AppVersion)
	fmt.Fprintf(&b, "transport        %s\n", f.TransportVersion)
	if man.Note != "" {
		fmt.Fprintf(&b, "note             %s\n", man.Note)
	}
	fmt.Fprintf(&b, "session          %.0fs\n", f.SessionSeconds)
	fmt.Fprintf(&b, "domain / user    %s / %s\n", man.Profile.Domain, man.Profile.ClientID)
	fmt.Fprintf(&b, "bearer           %s\n", man.Profile.Bearer)
	fmt.Fprintf(&b, "resolvers        %d configured, %d reporting\n", man.Profile.ResolverCount, len(f.Resolvers))
	fmt.Fprintf(&b, "timeline samples %d\n\n", man.TimelineSamples)

	if f.DownloadLimitMbps > 0 && f.UploadLimitMbps > 0 {
		fmt.Fprintf(&b, "Limits at export (Mbps)    %d down · %d up\n", f.DownloadLimitMbps, f.UploadLimitMbps)
	}
	fmt.Fprintf(&b, "Throughput (session average)\n")
	fmt.Fprintf(&b, "  download       %.2f Mbps (%s)\n", mbps(f.Downloaded, f.SessionSeconds), humanBytes(f.Downloaded))
	fmt.Fprintf(&b, "  upload         %.2f Mbps (%s)\n", mbps(f.Uploaded, f.SessionSeconds), humanBytes(f.Uploaded))
	fmt.Fprintf(&b, "  upstream payload %d B/query, streams %d\n\n", f.UploadPayloadBytes, f.Streams)

	fmt.Fprintf(&b, "Transport counters\n")
	loss := 0.0
	if f.Queries > 0 {
		loss = float64(f.Timeouts) / float64(f.Queries) * 100
	}
	fmt.Fprintf(&b, "  queries %d  replies %d  timeouts %d (%.1f%%)  hedges %d\n", f.Queries, f.Replies, f.Timeouts, loss, f.Hedges)
	fmt.Fprintf(&b, "  data budget %d, in-flight %d; read in-flight %d\n\n", f.DataBudget, f.DataInFlight, f.ReadInFlight)

	rows := append([]diagResolverRow(nil), f.Resolvers...)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Goodput > rows[j].Goodput })
	fmt.Fprintf(&b, "Per-resolver (by goodput)\n")
	fmt.Fprintf(&b, "  %-22s %7s %5s %5s %4s %6s %9s %s\n", "endpoint", "rtt_ms", "txcap", "rxcap", "str", "loss%", "down_KBs", "state")
	for _, r := range rows {
		state := "ok"
		if !r.Healthy {
			state = "DOWN"
		}
		fmt.Fprintf(&b, "  %-22s %7.0f %5d %5d %4d %6.1f %9.1f %s\n",
			r.Endpoint, r.RTTMS, r.TXCapacity, r.RXCapacity, r.AssignedStreams,
			r.RecentLossPercent, r.DownloadBPS/1024, state)
	}

	flags := diagBottlenecks(f, rows)
	if len(flags) > 0 {
		fmt.Fprintf(&b, "\nObservations\n")
		for _, s := range flags {
			fmt.Fprintf(&b, "  - %s\n", s)
		}
	}
	return b.String()
}

// diagBottlenecks derives a few plain-language observations from the final
// frame so a field tester (or whoever reads the archive) sees the likely limiter
// without parsing the raw JSON.
func diagBottlenecks(f diagFinal, rows []diagResolverRow) []string {
	var out []string
	if f.UploadPayloadBytes > 0 && f.UploadPayloadBytes < 400 {
		out = append(out, fmt.Sprintf("upstream payload is %d B/query at most. Compare useful bytes with write attempts over the upload interval.", f.UploadPayloadBytes))
	}
	if f.DataBudget > 0 && f.DataInFlight*4 < f.DataBudget {
		out = append(out, fmt.Sprintf("final in-flight count (%d) is below the budget (%d). Check the timeline for occupancy under load.", f.DataInFlight, f.DataBudget))
	}
	withStreams, lossy, lowRX := 0, 0, 0
	for _, r := range rows {
		if r.AssignedStreams > 0 {
			withStreams++
		}
		if r.RecentLossPercent >= 10 {
			lossy++
		}
		if r.Healthy && r.RXCapacity <= 2 {
			lowRX++
		}
	}
	if len(rows) > 0 && withStreams*2 < len(rows) {
		out = append(out, fmt.Sprintf("%d of %d resolvers have assigned streams at export time.", withStreams, len(rows)))
	}
	if lowRX > 0 {
		out = append(out, fmt.Sprintf("%d healthy resolver(s) have rx_capacity <= 2 at export time.", lowRX))
	}
	if lossy > 0 {
		out = append(out, fmt.Sprintf("%d resolver(s) show at least 10%% recent loss among recorded write outcomes. The cause is unknown.", lossy))
	}
	return out
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
