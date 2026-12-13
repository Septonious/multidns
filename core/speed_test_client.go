package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// SpeedTestResult contains only test traffic. Session timestamps line up with
// the diagnostic timeline. Probe latency is to the MultiDNS server.
type SpeedTestResult struct {
	Direction     string  `json:"direction"`
	State         string  `json:"state"`
	Start         float64 `json:"start_session_s"`
	TransferStart float64 `json:"transfer_session_s,omitempty"`
	Elapsed       float64 `json:"elapsed_s"`
	Bytes         int     `json:"bytes"`
	Total         int     `json:"total_bytes"`
	Mbps          float64 `json:"mbps"`
	BaselineMS    float64 `json:"baseline_ms,omitempty"`
	LoadedP95MS   float64 `json:"loaded_p95_ms,omitempty"`
	JitterMS      float64 `json:"jitter_ms,omitempty"`
	ProbeCount    int     `json:"loaded_probes"`
	Missed        int     `json:"missed_probes"`
	Message       string  `json:"message,omitempty"`
	// Elapsed milliseconds at each verified chunk, in completion order.
	CompletionMS []int64 `json:"completion_ms,omitempty"`
}

type speedTarget struct {
	address                  string
	tlsConfig                *tls.Config
	chunk, requests, workers int
}

var cloudflareSpeed = speedTarget{address: "speed.cloudflare.com:443", chunk: 1_000_000, requests: 16, workers: 4}

// RunSpeedTest uses the connected client's normal admission, pacing, and
// streaming upload. No app traffic, profile data or credentials enter HTTP.
func (c *Client) RunSpeedTest(ctx context.Context, direction string, publish func(SpeedTestResult)) SpeedTestResult {
	return c.measureSpeed(ctx, direction, cloudflareSpeed, publish)
}

// A bounded pipe lets TLS writes use the same streaming path as SOCKS instead
// of forcing a synchronous upload flush for every record. Closing it cancels
// the stream immediately, including when a peer never reads a POST.
type measurementConn struct {
	net.Conn
	stream *Conn
}

func (m measurementConn) Close() error {
	m.stream.Close()
	return m.Conn.Close()
}

func (c *Client) measurementDial(ctx context.Context, addr string) (net.Conn, error) {
	conn, err := c.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	s, ok := conn.(*Conn)
	if !ok {
		conn.Close()
		return nil, errors.New("test outside tunnel")
	}
	local, bridge := net.Pipe()
	go func() {
		defer bridge.Close()
		defer s.Close()
		if s.queuedACK {
			s.copyUpload(bridge)
		} else {
			io.Copy(s, bridge)
		}
	}()
	go func() {
		defer bridge.Close()
		defer s.Close()
		io.Copy(bridge, s)
	}()
	return measurementConn{local, s}, nil
}

// A 16 MB measurement at 1 Mbps takes at least 128 seconds. Budget for
// the selected direction at test start, with headroom for setup and loss.
func (c *Client) speedTestTimeout(direction string, total int) time.Duration {
	c.adaptiveMu.Lock()
	mbps := c.rxPacer.limit()
	if direction == "upload" {
		mbps = c.txPacer.limit()
	}
	c.adaptiveMu.Unlock()
	transfer := time.Duration(total) * time.Second / time.Duration(mbps*bytesPerMbps)
	return max(60*time.Second, 15*time.Second+transfer*3/2)
}

func (c *Client) measureSpeed(ctx context.Context, direction string, t speedTarget, publish func(SpeedTestResult)) SpeedTestResult {
	ctx, stop := context.WithTimeout(ctx, c.speedTestTimeout(direction, t.chunk*t.requests))
	defer stop()
	detach := context.AfterFunc(c.ctx, stop)
	defer detach()
	captureTiming := c.DiagnosticsEnabled()
	result := SpeedTestResult{Direction: direction, State: "preparing", Start: time.Since(c.started).Seconds(), Total: t.chunk * t.requests}
	fail := func(message string) SpeedTestResult {
		result.State, result.Message, result.Mbps = "failed", message, 0
		switch ctx.Err() {
		case context.Canceled:
			result.State, result.Message = "stopped", "Test stopped"
		case context.DeadlineExceeded:
			result.Message = "Test timed out"
		}
		return result
	}
	if direction != "download" && direction != "upload" {
		return fail("Unknown direction")
	}
	host, port, err := net.SplitHostPort(t.address)
	number, portErr := strconv.Atoi(port)
	if err != nil {
		return fail("Invalid test destination")
	}
	if portErr != nil || c.route(host, number, "tcp") != "tunnel" {
		return fail("Route the test destination through MultiDNS")
	}
	publish(result)
	var baseline []float64
	for i := 0; i < 3 && ctx.Err() == nil; i++ {
		if ms, ok := c.speedProbe(ctx); ok {
			baseline = append(baseline, ms)
		} else {
			result.Missed++
		}
	}
	if ctx.Err() != nil {
		return fail("Test interrupted")
	}
	if len(baseline) > 0 {
		sort.Float64s(baseline)
		result.BaselineMS = (baseline[len(baseline)/2] + baseline[(len(baseline)-1)/2]) / 2
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	tr := &http.Transport{
		DialContext: func(_ context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != t.address {
				return nil, errors.New("unexpected test destination")
			}
			// net/http may detach a dial from request cancellation to reuse
			// the socket. Bind even that dial to the lifetime of this test.
			dial, end := context.WithTimeout(run, 10*time.Second)
			defer end()
			return c.measurementDial(dial, addr)
		},
		TLSClientConfig: t.tlsConfig, TLSHandshakeTimeout: 10 * time.Second,
		DisableCompression: true, MaxConnsPerHost: t.workers, MaxIdleConnsPerHost: t.workers,
		MaxResponseHeaderBytes: 32 << 10,
	}
	defer tr.CloseIdleConnections()
	var payload []byte
	if direction == "upload" {
		payload = make([]byte, t.chunk)
	}
	start := time.Now()
	result.TransferStart = start.Sub(c.started).Seconds()
	result.State = "running"
	publish(result)
	probes := make(chan speedProbes, 1)
	go func() { probes <- c.loadedProbes(run) }()
	jobs := make(chan struct{}, t.requests)
	for i := 0; i < t.requests; i++ {
		jobs <- struct{}{}
	}
	close(jobs)
	completed := make(chan error, t.workers)
	var workers sync.WaitGroup
	for i := 0; i < t.workers; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range jobs {
				if run.Err() != nil {
					return
				}
				err := speedRequest(run, tr, t, payload)
				completed <- err
				if err != nil {
					return
				}
			}
		}()
	}
	go func() { workers.Wait(); close(completed) }()
	var firstErr error
	for err := range completed {
		if err != nil {
			if firstErr == nil {
				firstErr = err
				cancel()
			}
			continue
		}
		if firstErr != nil {
			continue
		}
		result.Bytes += t.chunk
		result.Elapsed = time.Since(start).Seconds()
		if captureTiming {
			if c.DiagnosticsEnabled() {
				result.CompletionMS = append(result.CompletionMS, int64(result.Elapsed*1000))
			} else {
				result.CompletionMS = nil
				captureTiming = false
			}
		}
		result.Mbps = float64(result.Bytes) * 8 / 1e6 / result.Elapsed
		publish(result)
	}
	cancel()
	samples := <-probes
	result.Missed += samples.missed
	result.ProbeCount = len(samples.rtt)
	result.LoadedP95MS, result.JitterMS = probeMetrics(samples.rtt)
	if firstErr != nil || ctx.Err() != nil || result.Bytes != result.Total {
		result.Elapsed = time.Since(start).Seconds()
		if errors.Is(firstErr, errTestResponse) {
			return fail("Incomplete or rejected test response")
		}
		return fail("Cannot reach the test service through MultiDNS")
	}
	result.State = "done"
	return result
}

var errTestResponse = errors.New("unexpected speed test response")

// Only credit a complete, successful HTTP exchange. A local socket accepting
// a write does not establish that the upload reached the service.
func speedRequest(ctx context.Context, tr http.RoundTripper, t speedTarget, payload []byte) error {
	url := "https://" + t.address
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		url += "/__up"
		method = http.MethodPost
		body = bytes.NewReader(payload)
	} else {
		url += fmt.Sprintf("/__down?bytes=%d", t.chunk)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	var wrote atomic.Bool
	if payload != nil {
		req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) { wrote.Store(info.Err == nil) },
		}))
	}
	req.Header.Set("Cache-Control", "no-store")
	req.Header.Set("Accept-Encoding", "identity")
	if payload != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	// RoundTrip deliberately does not follow redirects or use a cookie jar.
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errTestResponse
	}
	maxBytes := int64(t.chunk)
	if payload != nil {
		maxBytes = 64 << 10
	}
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || n > maxBytes || payload == nil && n != maxBytes || payload != nil && !wrote.Load() {
		return errTestResponse
	}
	return nil
}

func (c *Client) speedProbe(ctx context.Context) (float64, bool) {
	p, stop := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer stop()
	start := time.Now()
	err := c.Probe(p)
	return float64(time.Since(start)) / float64(time.Millisecond), err == nil
}

type speedProbes struct {
	rtt    []float64
	missed int
}

func (c *Client) loadedProbes(ctx context.Context) speedProbes {
	var p speedProbes
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return p
		case <-tick.C:
			ms, ok := c.speedProbe(ctx)
			if ctx.Err() != nil {
				return p
			}
			if ok {
				p.rtt = append(p.rtt, ms)
			} else {
				p.missed++
			}
		}
	}
}

// Nearest-rank p95 and mean absolute change between consecutive successes.
func probeMetrics(samples []float64) (p95, jitter float64) {
	if len(samples) == 0 {
		return 0, 0
	}
	for i := 1; i < len(samples); i++ {
		jitter += math.Abs(samples[i] - samples[i-1])
	}
	jitter /= float64(max(1, len(samples)-1))
	sort.Float64s(samples)
	return samples[(len(samples)*95-1)/100], jitter
}
