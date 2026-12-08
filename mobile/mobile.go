// Package mobile exposes a deliberately small gomobile-compatible API.
package mobile

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Septonious/multidns/core"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

type Protector interface{ Protect(fd int) bool }
type Events interface{ OnEvent(message string) }
type Engine struct {
	mu            sync.Mutex
	client        *core.Client
	listener      net.Listener
	scanCancel    context.CancelFunc
	latencyCancel context.CancelFunc
	startCancel   context.CancelFunc
	generation    uint64
	stopped       bool
}

func NewEngine() *Engine { return &Engine{} }
func (e *Engine) NetworkChanged() {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()
	if c != nil {
		c.ResetSockets()
	}
}
func Validate(profile string) error { _, e := core.ParseProfile(profile); return e }
func (e *Engine) Start(profile string, port int, protector Protector) error {
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return fmt.Errorf("engine stopped; create a new engine to reconnect")
	}
	if e.client != nil || e.startCancel != nil {
		e.mu.Unlock()
		return fmt.Errorf("already running")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	e.startCancel = cancel
	e.generation++
	generation := e.generation
	e.mu.Unlock()
	defer func() {
		cancel()
		e.mu.Lock()
		if e.generation == generation {
			e.startCancel = nil
		}
		e.mu.Unlock()
	}()
	p, err := core.ParseProfile(profile)
	if err != nil {
		return err
	}
	// Startup has a deadline, but the connected client lives until Stop.
	clientCtx, clientCancel := context.WithCancel(context.Background())
	stop := context.AfterFunc(ctx, clientCancel)
	defer stop()
	c, err := core.NewClientContext(clientCtx, p, protector)
	if err != nil {
		clientCancel()
		return err
	}
	c.SetDiagnostics(false)
	if err = c.Probe(ctx); err != nil {
		clientCancel()
		c.Close()
		return err
	}
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		clientCancel()
		c.Close()
		return err
	}
	e.mu.Lock()
	if ctx.Err() != nil || e.generation != generation || !stop() {
		e.mu.Unlock()
		clientCancel()
		c.Close()
		l.Close()
		return context.Canceled
	}
	e.client, e.listener = c, l
	e.mu.Unlock()
	go c.ServeSOCKS(l)
	return nil
}
func (e *Engine) Stop() {
	e.mu.Lock()
	e.stopped = true
	cancel, c, l := e.startCancel, e.client, e.listener
	latencyCancel := e.latencyCancel
	scanCancel := e.scanCancel
	e.startCancel, e.client, e.listener = nil, nil, nil
	e.generation++
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if latencyCancel != nil {
		latencyCancel()
	}
	if scanCancel != nil {
		scanCancel()
	}
	if l != nil {
		l.Close()
	}
	if c != nil {
		c.Close()
	}
}
func (e *Engine) Stats() string {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()
	if c == nil {
		return "{}"
	}
	return c.SummaryJSON()
}
func (e *Engine) DebugStats() string {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()
	if c == nil || !c.DiagnosticsEnabled() {
		return "{}"
	}
	return c.StatsJSON()
}
func (e *Engine) SetDiagnostics(enabled bool) {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()
	if c != nil {
		c.SetDiagnostics(enabled)
	}
}
func (e *Engine) Scan(options string, protector Protector, events Events) error {
	return e.scan(options, nil, protector, events)
}

func (e *Engine) ScanFile(options, path string, protector Protector, events Events) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return e.scan(options, file, protector, events)
}

func (e *Engine) scan(options string, input io.Reader, protector Protector, events Events) error {
	var o core.ScanOptions
	if err := json.Unmarshal([]byte(options), &o); err != nil {
		return err
	}
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return context.Canceled
	}
	if e.scanCancel != nil {
		e.mu.Unlock()
		return fmt.Errorf("scan already running")
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.scanCancel = cancel
	e.mu.Unlock()
	defer func() { cancel(); e.mu.Lock(); e.scanCancel = nil; e.mu.Unlock() }()
	if input == nil {
		input = strings.NewReader(o.Ranges)
	}
	return core.ScanTargets(ctx, o, input, protector, func(r core.ScanResult) {
		if events != nil {
			events.OnEvent(r.JSON())
		}
	})
}

func (e *Engine) StopScan() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.scanCancel != nil {
		e.scanCancel()
	}
}

func (e *Engine) TestLatency(profile string, events Events) error {
	p, err := core.ParseProfile(profile)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		cancel()
		return context.Canceled
	}
	if e.latencyCancel != nil {
		e.mu.Unlock()
		cancel()
		return fmt.Errorf("latency test already running")
	}
	e.latencyCancel = cancel
	e.mu.Unlock()
	defer func() { cancel(); e.mu.Lock(); e.latencyCancel = nil; e.mu.Unlock() }()
	c, err := core.NewClientContext(ctx, p, nil)
	if err != nil {
		return err
	}
	defer c.Close()
	c.TestLatency(ctx, func(h core.ResolverHealth) {
		if events != nil {
			b, _ := json.Marshal(h)
			events.OnEvent(string(b))
		}
	})
	return ctx.Err()
}

func NormalizeResolver(endpoint string) (string, error) { return core.Endpoint(endpoint) }

func ValidateScan(options string) error {
	var o core.ScanOptions
	if err := json.Unmarshal([]byte(options), &o); err != nil {
		return err
	}
	return core.ValidateScan(o)
}

func InspectEndpointList(input string) string {
	b, _ := json.Marshal(core.InspectEndpointList(input))
	return string(b)
}

func ScanTotal(options string) (int64, error) {
	var o core.ScanOptions
	if err := json.Unmarshal([]byte(options), &o); err != nil {
		return 0, err
	}
	n, e := core.ScanTotal(o)
	return int64(n), e
}
