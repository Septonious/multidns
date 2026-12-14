package core

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/miekg/dns"
)

type Protector interface{ Protect(fd int) bool }
type Stats struct {
	SessionSeconds     float64 `json:"session_seconds"`
	DataBudget         int     `json:"data_budget"`
	DataInFlight       int     `json:"data_in_flight"`
	ReadInFlight       int     `json:"read_in_flight"`
	ActiveUploads      int64   `json:"active_uploads"`
	ProxyUploadPending int64   `json:"proxy_upload_pending_bytes"`

	UploadPayloadBytes int    `json:"upload_payload_bytes"`
	LoadedRTTLimitMS   int    `json:"loaded_rtt_limit_ms"`
	Exchanges          uint64 `json:"exchanges"`
	Timeouts           uint64 `json:"timeouts"`
	DNSErrors          uint64 `json:"dns_errors"`
	InvalidReplies     uint64 `json:"invalid_replies"`
	SocketErrors       uint64 `json:"socket_errors"`
	NetworkChanges     uint64 `json:"network_changes"`
	TransportVersion   string `json:"transport_version"`
	PeerUploadWindow   uint32 `json:"peer_upload_window"`
	Hedges             uint64 `json:"hedges"`
	DataHedges         uint64 `json:"data_hedges"`
	ControlHedges      uint64 `json:"control_hedges"`

	Queries    uint64 `json:"queries"`
	Replies    uint64 `json:"replies"`
	Retries    uint64 `json:"retries"`
	Waits      uint64 `json:"waits"`
	Uploaded   uint64 `json:"uploaded"`
	Downloaded uint64 `json:"downloaded"`
	Streams    int64  `json:"streams"`
}
type Client struct {
	// Cellular upload recovery and write diagnostics, protected by adaptiveMu.
	uploadRecovery                              uploadRecovery
	txHedges, txRetries, txPacingUS             uint64
	promptWriteAt                               time.Time
	orderedHedges                               int
	admissionTimer                              *time.Timer
	readGuard                                   receiveGuard
	replayReplies, invalidEnvelopes, invalidDNS atomic.Uint64
	rev4Mu                                      sync.Mutex
	rev4                                        *rev4ClientSession
	rev4Starting                                chan struct{}
	rev4Hello                                   *rev4ClientHello
	rev4RetryAt                                 time.Time
	diagnostics                                 atomic.Bool
	started                                     time.Time
	firstPathUS, sweepUS, connectedUS           atomic.Int64
	leasedData, leasedReads, leasedWrites       int
	bulkWrites                                  int
	writeGuard                                  transmitGuard

	dataHedges, controlHedges        atomic.Uint64
	txWaits, rxWaits, limitedReplies atomic.Uint64
	reorderWaits, reorderWaitUS      atomic.Uint64
	flowCredits                      map[flowKey]*flowCredit
	activeReaders                    map[uint32]time.Time
	activeUploads                    atomic.Int64

	admissionChoice      *admission
	admissionChoiceAt    time.Time
	admissionChoiceValid bool

	socketsMu    sync.Mutex
	sockets      map[string]*resolverSocket
	socketsEpoch uint64

	adaptiveMu    sync.Mutex
	groups        []Group
	health        map[string]*ResolverHealth
	paths         map[string]*pathState
	spares        []string
	deficits      []float64
	pathDeficits  map[string]float64
	waitingWrites int
	admissions    []*admission
	socketOpened  map[string]bool

	namesMu   sync.RWMutex
	names     map[string]nameEntry
	proxies   sync.Map
	closeOnce sync.Once

	Profile                                                                      Profile
	session                                                                      uint64
	next                                                                         atomic.Uint32
	cursor                                                                       atomic.Uint64
	proxyUploadPending                                                           atomic.Int64
	queries, replies, retries, waits, uploaded, downloaded                       atomic.Uint64
	streams                                                                      atomic.Int64
	exchanges, timeouts, dnsErrors, invalidReplies, socketErrors, networkChanges atomic.Uint64
	hedges                                                                       atomic.Uint64
	peerUploadWindow                                                             atomic.Uint32
	networkKind                                                                  atomic.Int32

	dialer     *net.Dialer
	ctx        context.Context
	cancel     context.CancelFunc
	slots      chan struct{}
	readSlots  chan struct{}
	dataSlots  chan struct{}
	uploadSize int
}

func NewClient(p Profile, protector Protector) (*Client, error) {
	return NewClientContext(context.Background(), p, protector)
}

// NewRev4Client creates an automatically paired Rev4 transport. The host owns
// parent for the lifetime of the client. Detailed diagnostics start disabled.
// The protector must remain valid until the client is closed.
func NewRev4Client(parent context.Context, p Profile, protector Protector) (*Client, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if p.ProtocolVersion != 4 {
		return nil, fmt.Errorf("a Rev4 profile and credentials are required")
	}
	p = p.clone()
	if err := p.validateInput(); err != nil {
		return nil, err
	}
	return startClient(parent, p, protector, false)
}

// NewClientContext preserves the supplied profile's scheduling mode and
// enables diagnostics for compatibility. Hosts should use NewRev4Client.
func NewClientContext(parent context.Context, p Profile, protector Protector) (*Client, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	p = p.clone()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return startClient(parent, p, protector, true)
}

func startClient(parent context.Context, p Profile, protector Protector, diagnostics bool) (*Client, error) {
	ctx, cancel := context.WithCancel(parent)
	globalBudget, readBudget, dataBudget := 128, 96, 120
	if p.Adaptive {
		// Reserve control capacity even when all data slots are in use.
		// Dynamic guards can lower the active budgets below these safety bounds.
		dataSum, readSum := poolConcurrencyBudget(p)
		dataBudget = min(2048, max(240, dataSum))
		readBudget = min(1024, max(160, readSum))
		globalBudget = dataBudget + 16
	}
	c := &Client{started: time.Now(), Profile: p, dialer: &net.Dialer{Timeout: 10 * time.Second}, ctx: ctx, cancel: cancel, slots: make(chan struct{}, globalBudget), names: map[string]nameEntry{}, sockets: map[string]*resolverSocket{}}
	// Idle download polls must leave capacity for uploads and control requests.
	c.readSlots = make(chan struct{}, readBudget)
	c.dataSlots = make(chan struct{}, dataBudget)
	c.socketOpened = map[string]bool{}
	c.diagnostics.Store(diagnostics)
	c.uploadSize = uploadCapacity(p)
	for _, settings := range p.ResolverSettings {
		if settings.UploadMTU > 0 {
			c.uploadSize = min(c.uploadSize, settings.UploadMTU)
		}
	}
	var b [8]byte
	if _, e := rand.Read(b[:]); e != nil {
		cancel()
		return nil, e
	}
	c.session = binary.BigEndian.Uint64(b[:])
	if protector != nil {
		c.dialer.Control = func(_, _ string, raw syscall.RawConn) error {
			var e error
			e2 := raw.Control(func(fd uintptr) {
				if !protector.Protect(int(fd)) {
					e = fmt.Errorf("socket protection failed")
				}
			})
			if e2 != nil {
				return e2
			}
			return e
		}
	}
	c.groups = append([]Group(nil), p.Groups...)
	c.health = map[string]*ResolverHealth{}
	context.AfterFunc(ctx, c.releaseResources)
	switch {
	case p.Automatic && p.ProtocolVersion == 4:
		if err := c.startDiscovery(); err != nil {
			c.Close()
			return nil, err
		}
	case p.Automatic:
		ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
		c.TestLatency(ctx, nil)
		cancel()
		if err := c.ctx.Err(); err != nil {
			c.Close()
			return nil, err
		}
		if !c.regroup() {
			c.Close()
			return nil, fmt.Errorf("no healthy resolvers passed startup checks")
		}
		go c.maintain()
	case p.Adaptive:
		go c.maintain()
	}
	if p.ProtocolVersion == 4 {
		go c.maintainRev4Session()
	}
	return c, nil
}

// Close stops the client and releases its sockets. Repeated calls are safe.
func (c *Client) Close() {
	c.cancel()
	c.releaseResources()
}

func (c *Client) releaseResources() {
	c.closeOnce.Do(func() {
		c.socketsMu.Lock()
		sockets := c.sockets
		c.sockets = nil
		c.socketsMu.Unlock()
		for _, socket := range sockets {
			socket.close()
		}
		c.proxies.Range(func(key, _ any) bool {
			key.(net.Conn).Close()
			return true
		})
	})
}
func (c *Client) Stats() Stats {
	return Stats{SessionSeconds: time.Since(c.started).Seconds(), DataBudget: cap(c.dataSlots), DataInFlight: len(c.dataSlots), ReadInFlight: len(c.readSlots), ActiveUploads: c.activeUploads.Load(), ProxyUploadPending: c.proxyUploadPending.Load(), UploadPayloadBytes: c.uploadSize, LoadedRTTLimitMS: c.Profile.LoadedRTTLimitMS, TransportVersion: c.transportVersion(), PeerUploadWindow: c.peerUploadWindow.Load(), Hedges: c.hedges.Load(), DataHedges: c.dataHedges.Load(), ControlHedges: c.controlHedges.Load(), Exchanges: c.exchanges.Load(), Timeouts: c.timeouts.Load(), DNSErrors: c.dnsErrors.Load(), InvalidReplies: c.invalidReplies.Load(), SocketErrors: c.socketErrors.Load(), NetworkChanges: c.networkChanges.Load(), Queries: c.queries.Load(), Replies: c.replies.Load(), Retries: c.retries.Load(), Waits: c.waits.Load(), Uploaded: c.uploaded.Load(), Downloaded: c.downloaded.Load(), Streams: c.streams.Load()}
}
func (c *Client) StatsJSON() string {
	c.adaptiveMu.Lock()
	spares := append([]string(nil), c.spares...)
	queued := len(c.admissions)
	guard := c.readGuard.snapshot(c.receiveLimitLocked())
	writeGuard := c.writeGuard.snapshot(c.transmitLimitLocked(), c.bulkWrites)
	oldestMS := 0.0
	for _, a := range c.admissions {
		oldestMS = max(oldestMS, float64(time.Since(a.started).Microseconds())/1000)
	}
	c.adaptiveMu.Unlock()
	b, _ := json.Marshal(struct {
		Stats
		FirstPathMS   float64            `json:"first_resolver_ms,omitempty"`
		SweepMS       float64            `json:"initial_sweep_ms,omitempty"`
		ConnectedMS   float64            `json:"first_probe_ms,omitempty"`
		Bearer        string             `json:"bearer,omitempty"`
		Groups        []Group            `json:"groups"`
		Resolvers     []ResolverHealth   `json:"resolvers"`
		Spares        []string           `json:"spares"`
		Queued        int                `json:"admission_queued"`
		OldestMS      float64            `json:"oldest_admission_ms"`
		ReceiveGuard  receiveGuardStats  `json:"receive_guard"`
		TransmitGuard transmitGuardStats `json:"transmit_guard"`
		TXWaits       uint64             `json:"tx_waits,omitempty"`
		RXWaits       uint64             `json:"rx_waits,omitempty"`
		ReorderWaits  uint64             `json:"tx_reorder_waits,omitempty"`
		ReorderMS     float64            `json:"tx_reorder_wait_ms,omitempty"`
		InvalidDetail invalidReplyStats  `json:"invalid_reply_detail"`
	}{
		FirstPathMS: float64(c.firstPathUS.Load()) / 1000, SweepMS: float64(c.sweepUS.Load()) / 1000,
		ConnectedMS: float64(c.connectedUS.Load()) / 1000,
		Stats:       c.Stats(), Bearer: c.BearerName(), Groups: c.groupsSnapshot(), Resolvers: c.healthSnapshot(), Spares: spares,
		Queued: queued, OldestMS: oldestMS, ReceiveGuard: guard, TransmitGuard: writeGuard,
		TXWaits: c.txWaits.Load(), RXWaits: c.rxWaits.Load(), ReorderWaits: c.reorderWaits.Load(),
		ReorderMS: float64(c.reorderWaitUS.Load()) / 1000, InvalidDetail: c.invalidReplyStats(),
	})
	return string(b)
}
func freshNonce() uint64 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return uint64(time.Now().Unix())<<32 | uint64(binary.BigEndian.Uint32(b[:]))
}
func (c *Client) race(ctx context.Context, f frame, group int) (frame, error) {
	f.Session = c.session
	if c.Profile.ProtocolVersion != 4 {
		f.Nonce = freshNonce()
	}
	m, request, e := c.makeRPC(ctx, &f)
	if e != nil {
		return frame{}, e
	}
	c.exchanges.Add(1)
	type result struct {
		f frame
		e error
	}
	adaptiveData := c.Profile.Adaptive && (f.Op == opRead || f.Op == opWrite)
	var targets []string
	if !adaptiveData {
		groups := c.groupsSnapshot()
		targets = c.raceTargets(groups[group%len(groups)], f.isBulk())
	}
	hedgeDelay := time.Duration(0)
	if c.Profile.Adaptive && f.Op != opRead && f.Op != opWrite {
		targets, hedgeDelay = c.controlTargets(targets)
	}
	var primaryRelease func()
	var trackDeadline bool
	generation := c.networkChanges.Load()
	if adaptiveData {
		var primary string
		primary, primaryRelease, e = c.acquirePriorityPath(ctx, targets, f.Op, f.Bulk, f.Stream, f.foreground)
		if e != nil {
			return frame{}, e
		}
		// A backup comes from the live pool at send time. Group shape must not
		// decide whether an ordered stream can escape a lost primary packet.
		targets = []string{primary, ""}
		bulk := f.isBulk()
		hedgeDelay = c.hedgeDelay(primary, f.Op, bulk)
		// Foreground writes intentionally race before one RTT. They do
		// not supply evidence of slow delivery.
		trackDeadline = c.Profile.ProtocolVersion == 4 && (bulk || f.Op == opRead)
	}
	// Start the backup clock at dispatch. Time spent waiting for local slots
	// or pacing is not evidence that the remote resolver is slow.
	var dispatched chan struct{}
	if adaptiveData && hedgeDelay > 0 && c.Profile.ProtocolVersion == 4 {
		dispatched = make(chan struct{})
	}
	backupNow := make(chan struct{})
	var startBackups sync.Once
	results := make(chan result, len(targets))
	raceCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	defer cancel()
	for index, addr := range targets {
		go func(addr string, index int) {
			urgentRepair := false
			if index > 0 && hedgeDelay > 0 {
				if dispatched != nil {
					select {
					case <-dispatched:
					case <-raceCtx.Done():
						results <- result{e: raceCtx.Err()}
						return
					}
				}
				timer := time.NewTimer(hedgeDelay)
				select {
				case <-timer.C:
					if trackDeadline {
						c.recordLatePrimary(raceCtx, targets[0], f.Op, generation)
					}
				case <-backupNow:
				case <-raceCtx.Done():
					timer.Stop()
					results <- result{e: raceCtx.Err()}
					return
				}
				timer.Stop()
			}
			var release func()
			var err error
			if index == 0 && primaryRelease != nil {
				release = primaryRelease
			} else if index > 0 && primaryRelease != nil {
				urgentRepair = c.Profile.ProtocolVersion == 4 && (!f.isBulk() || f.repair != nil && (f.repair() || c.wideCellularPool()))
				addr, release, err = c.tryAlternative(targets[0], f.Op, f.Stream, urgentRepair)
			} else {
				release, err = c.acquirePath(raceCtx, addr, f.Op)
			}
			if err != nil {
				results <- result{e: err}
				return
			}
			admittedAt := time.Now()
			wireDone := finishedDNS
			releases := []func(){release}
			defer func() {
				if !c.Profile.Adaptive {
					wireDone = finishedDNS
				}
				releaseAll := func() {
					for i := len(releases) - 1; i >= 0; i-- {
						releases[i]()
					}
				}
				select {
				case <-wireDone:
					releaseAll()
				default:
					go func() {
						select {
						case <-wireDone:
						case <-c.ctx.Done():
						}
						releaseAll()
					}()
				}
			}()
			if f.Op == opRead {
				select {
				case c.readSlots <- struct{}{}:
					releases = append(releases, func() { <-c.readSlots })
				case <-raceCtx.Done():
					results <- result{e: raceCtx.Err()}
					return
				}
			}
			if f.Op == opRead || f.Op == opWrite {
				select {
				case c.dataSlots <- struct{}{}:
					releases = append(releases, func() { <-c.dataSlots })
				case <-raceCtx.Done():
					results <- result{e: raceCtx.Err()}
					return
				}
			}
			select {
			case c.slots <- struct{}{}:
				releases = append(releases, func() { <-c.slots })
			case <-raceCtx.Done():
				results <- result{e: raceCtx.Err()}
				return
			}
			// The ordered head can change while waiting for an ACK. Classify
			// the exchange once, at dispatch, before that can happen.
			bulkData := (f.Op == opWrite || f.Op == opRead) && !urgentRepair && f.isBulk()
			if bulkData {
				if err := c.paceData(raceCtx, addr, f.Op); err != nil {
					results <- result{e: err}
					return
				}
			}
			c.recordStart(addr)
			c.adaptiveMu.Lock()
			if h := c.health[addr]; h != nil {
				waitMS := 0.0
				if c.diagnostics.Load() {
					waitMS = float64(time.Since(admittedAt).Microseconds()) / 1000
				}
				h.SlotWaitMS = .875*h.SlotWaitMS + .125*waitMS
				h.MaxSlotWaitMS = max(h.MaxSlotWaitMS, waitMS)
				if f.Op == opWrite {
					h.TXQueries++
					if index > 0 && hedgeDelay > 0 {
						c.txHedges++
					}
					if f.Retry {
						c.txRetries++
					}
				} else if f.Op == opRead {
					h.RXQueries++
				}
				if f.Retry {
					h.Retransmissions++
				}
				if index > 0 && hedgeDelay > 0 {
					h.Hedges++
				}
			}
			c.adaptiveMu.Unlock()
			c.queries.Add(1)
			if index > 0 && hedgeDelay > 0 {
				c.hedges.Add(1)
				if f.Op == opRead || f.Op == opWrite {
					c.dataHedges.Add(1)
				} else {
					c.controlHedges.Add(1)
				}
			}
			if index == 0 && dispatched != nil {
				close(dispatched)
			}
			attempt := c.exchangePathDNS(raceCtx, m, addr, f.Op)
			r, err := attempt.message, attempt.err
			wireDone = attempt.done
			var answer frame
			if err == nil && r.Rcode != dns.RcodeSuccess {
				err = dnsFailure{r.Rcode}
			}
			if err == nil {
				answer, err = c.parseRPC(r, f, request)
				if err != nil {
					err = fmt.Errorf("%w: %w", errInvalidReply, err)
				}
				if err == nil && (answer.Session != f.Session || answer.Stream != f.Stream || answer.Seq != f.Seq || answer.Nonce != f.Nonce || answer.Op != f.Op || len(answer.Data) == 0) {
					err = fmt.Errorf("%w: mismatched response", errInvalidReply)
				}
			}
			size := 0
			if err == nil {
				c.recordTransportSuccess(addr, attempt)
			}
			if err == nil && answer.Data[0] == statusOK {
				if f.Op == opRead {
					size = len(answer.Data) - 1
				} else if f.Op == opWrite {
					size = len(f.Data)
				}
			}
			// A tiny WAIT is not evidence that this path can carry large replies.
			if attempt.fallback && f.Op == opRead && (err != nil || size > 0) {
				c.recordTCPFallback(addr, err, raceCtx.Err() != nil, attempt.generation)
			}
			if err != nil && raceCtx.Err() == nil {
				c.recordFailure(err)
			}
			c.recordEnd(addr, attempt.elapsed, size, f.Op, err, raceCtx.Err() != nil, exchangeFeedback{
				generation:  attempt.generation,
				bulkPrimary: bulkData && index == 0 && !f.Retry && !attempt.fallback,
			})
			if err == nil {
				c.replies.Add(1)
			}
			if index == 0 && err != nil {
				startBackups.Do(func() { close(backupNow) })
			}
			results <- result{answer, err}
		}(addr, index)
	}
	var last error
	for range targets {
		r := <-results
		if r.e == nil {
			return r.f, nil
		}
		last = r.e
	}
	return frame{}, last
}
func (c *Client) rpc(ctx context.Context, f frame, base int) ([]byte, error) {
	return c.rpcACK(ctx, f, base, nil)
}

var errReadPending = errors.New("download chunk not ready")

func (c *Client) rpcACK(ctx context.Context, f frame, base int, ack func() uint32, waitOnce ...bool) ([]byte, error) {
	delay := 20 * time.Millisecond
	idleWaits := 0
	group := base
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.ctx.Done():
			return nil, net.ErrClosed
		default:
		}
		if ack != nil {
			f.Ack = ack()
		}
		var wake <-chan struct{}
		if f.wake != nil {
			wake = f.wake()
		}
		answer, e := c.race(ctx, f, group)
		f.Retry = false
		if e == nil {
			switch answer.Data[0] {
			case statusOK:
				return answer.Data[1:], nil
			case statusEOF:
				return nil, io.EOF
			case statusError:
				return nil, fmt.Errorf("server rejected operation %d", f.Op)
			case statusWait:
				c.waits.Add(1)
				if c.diagnostics.Load() {
					if f.Op == opWrite {
						c.txWaits.Add(1)
					} else if f.Op == opRead {
						c.rxWaits.Add(1)
					}
				}
				if len(waitOnce) > 0 && waitOnce[0] {
					return nil, errReadPending
				}
				if f.Op == opRead {
					delay = 20 * time.Millisecond
					if c.Profile.Adaptive {
						idleWaits++
						delay = time.Duration(20<<min(3, idleWaits-1)) * time.Millisecond
					}
				}
			}
		} else {
			if ctx.Err() != nil || c.ctx.Err() != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, net.ErrClosed
			}
			if errors.Is(e, ErrSessionExpired) {
				return nil, e
			}
			c.retries.Add(1)
			f.Retry = true
			// Adaptive data reacquires a path from the live pool on every
			// attempt. Scoring all groups here produces an unused result.
			if !c.Profile.Adaptive || (f.Op != opRead && f.Op != opWrite) {
				group = c.chooseGroup(group+1, f.Bulk, f.Op)
			}
			delay = time.Millisecond
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-c.ctx.Done():
			timer.Stop()
			return nil, net.ErrClosed
		case <-timer.C:
		case <-wake:
			timer.Stop()
			idleWaits = 0
			delay = 20 * time.Millisecond
		}
		delay = min(delay*2, 200*time.Millisecond)
	}
}
func (c *Client) Probe(ctx context.Context) error {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	out, e := c.rpc(ctx, frame{Op: opProbe, Data: b}, 0)
	if e == nil && string(out) != string(b) {
		e = fmt.Errorf("probe mismatch")
	}
	if e == nil && c.Profile.ProtocolVersion == 4 {
		c.connectedUS.CompareAndSwap(0, time.Since(c.started).Microseconds())
	}
	return e
}

// Do not recycle a stream number while the server may still have the old
// stream. Rev4.2 encodes stream numbers in two bytes and reserves zero.
func (c *Client) nextStreamID() (uint32, error) {
	limit := ^uint32(0)
	if c.Profile.ProtocolVersion == 4 {
		limit = 1<<16 - 1
	}
	for {
		last := c.next.Load()
		if last >= limit {
			return 0, ErrSessionExpired
		}
		if c.next.CompareAndSwap(last, last+1) {
			return last + 1, nil
		}
	}
}

// DialContext opens a TCP stream or connected UDP socket. The dial context
// covers opening the connection. Established tunnel streams follow the client.
func (c *Client) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if network != "tcp" && network != "udp" {
		return nil, net.UnknownNetworkError(network)
	}
	host, portText, e := net.SplitHostPort(address)
	if e != nil {
		return nil, e
	}
	port, err := strconv.Atoi(portText)
	if host == "" || err != nil || port < 1 || port > 65535 || portText[0] == '+' {
		return nil, &net.AddrError{Err: "expected a host and numeric port (1..65535)", Addr: address}
	}
	switch c.route(host, port, network) {
	case "block":
		return nil, fmt.Errorf("blocked by routing rule")
	case "direct":
		dialCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(c.ctx, cancel)
		defer stop()
		return c.dialer.DialContext(dialCtx, network, address)
	}
	data := []byte(address)
	if network == "udp" {
		data = []byte("udp:" + address)
	}
	if c.Profile.ProtocolVersion == 4 && len(data) > c.uploadSize && len(data) > uploadCapacity(c.Profile) {
		return nil, &net.AddrError{Err: "destination exceeds Rev4 opening frame", Addr: address}
	}
	id, err := c.nextStreamID()
	if err != nil {
		return nil, err
	}
	base := int(c.cursor.Add(1) % uint64(len(c.groupsSnapshot())))
	readSize := c.readCapacity()
	opened, e := c.rpc(ctx, frame{Op: opOpen, Stream: id, Seq: queuedWriteACK | extendedUploadWindow | uint32(readSize)<<8, Data: data}, base)
	if e != nil {
		return nil, e
	}
	streamCtx, cancel := context.WithCancel(c.ctx)
	s := &Conn{client: c, id: id, base: base, remote: tunnelAddr{network, address}, readSize: readSize, ctx: streamCtx, cancel: cancel, queuedACK: len(opened) == 1 && opened[0]&byte(queuedWriteACK) != 0}
	s.writeLimit = 64
	if s.queuedACK && opened[0]&byte(extendedUploadWindow) != 0 {
		s.writeLimit = largeUploadWindow
	}
	for old := c.peerUploadWindow.Load(); uint32(s.writeLimit) > old; old = c.peerUploadWindow.Load() {
		if c.peerUploadWindow.CompareAndSwap(old, uint32(s.writeLimit)) {
			break
		}
	}
	s.readWake = make(chan struct{}, 1)
	s.reads = make(chan readResult, c.Profile.Window)
	c.streams.Add(1)
	go s.prefetch()
	if network == "udp" {
		return &datagramConn{Conn: s}, nil
	}
	return s, nil
}

type readResult struct {
	b []byte
	e error
}
type Conn struct {
	activityMu sync.Mutex
	activity   chan struct{}

	queuedACK  bool
	writeLimit int
	readSize   int
	readWake   chan struct{}
	traffic    atomic.Uint64
	readBytes  atomic.Uint64

	client                      *Client
	id                          uint32
	base                        int
	ctx                         context.Context
	cancel                      context.CancelFunc
	readMu, writeMu             sync.Mutex
	readDeadline, writeDeadline operationDeadline
	writeErr                    error
	remote                      tunnelAddr
	readSeq                     atomic.Uint32
	writeHead                   atomic.Uint32
	headSeq                     atomic.Uint32 // next chunk required by ordered delivery
	writeSeq                    uint32
	reads                       chan readResult
	buffer                      []byte
	closeOnce                   sync.Once
}

func (s *Conn) group(seq uint32, op byte) int {
	base := s.base
	if s.client.Profile.Adaptive {
		return base // shared admission and global backups choose the actual path
	}
	if s.client.Profile.Mode != "affinity" {
		base += int(seq)
	}
	return s.client.chooseGroup(base, s.traffic.Load() >= 4096, op)
}

// window scales sustained transfers across independent groups, within the
// peer's negotiated reorder bound and the client's shared request budget.
func (s *Conn) window(operation ...byte) int {
	op := byte(opRead)
	if len(operation) > 0 {
		op = operation[0]
	}
	return s.transferWindow(op, false)
}

// A substantial pending write establishes upload demand before the first
// ordered 4 KiB have returned. Keep it paced and under the same per-flow
// share as steady-state bulk data. A small interactive write stays small.
func (s *Conn) queuedUpload(n int) bool {
	return n >= 4096 && s.client.Profile.ProtocolVersion == 4 && s.client.Profile.Adaptive &&
		s.writeLimit >= largeUploadWindow && cap(s.client.dataSlots) >= largeUploadWindow
}

func (s *Conn) transferWindow(op byte, demand bool) int {
	if !s.client.Profile.Adaptive {
		return s.client.Profile.Window
	}
	base := s.client.Profile.Window
	capacity := max(1, s.client.dataCapacity(op))
	peers := 1
	if op == opWrite {
		peers = max(1, int(s.client.activeUploads.Load()))
	} else {
		peers = s.client.readerCount()
	}
	// Reads keep the historical flat per-stream ceiling (download fans out across
	// streams against the summed read budget). A single upload flow instead rides
	// one stream, so clamping it to a flat window caps upload at one window's worth
	// of in-flight queries no matter how many resolvers exist. Let the upload
	// ceiling scale with the summed per-path write capacity — the upload analogue
	// of the summed download budget — bounded by the selective-ACK reorder window
	// (s.writeLimit, negotiated up to largeUploadWindow). Per-path AIMD still caps
	// each resolver, so a small or lossy pool keeps a small window.
	ceiling := 64
	shiftCap := 5
	if op == opWrite {
		ceiling = max(64, s.writeLimit)
		shiftCap = 8
	}
	traffic := s.traffic.Load()
	if demand && op == opWrite {
		traffic -= min(traffic, s.readBytes.Load())
	}
	if op == opRead && s.client.Profile.ProtocolVersion == 4 {
		// Uploaded bytes do not imply demand for replies. An interactive
		// response should not start 64 long polls on an upload-only socket.
		traffic = s.readBytes.Load()
		if traffic < uint64(s.readSize) {
			base = min(base, 2)
		}
	}
	desired := base
	if traffic >= 4096 {
		desired = min(ceiling, base<<min(shiftCap, int(traffic/4096)))
	}
	if demand && op == opWrite {
		// Start with at most 48 chunks. Each ordered KiB opens another
		// eight, bounded by the negotiated window and available capacity.
		desired = max(desired, min(48, base*6)+8*int(min(32, traffic/1024)))
	}
	// Share a pool window across active flows, with two refill positions per
	// flow. Previously every stream independently offered the entire pool budget.
	share := (capacity+peers-1)/peers + 2
	return max(1, min(ceiling, desired, share))
}

// progressWindow is local to prefetch. An upload stream may receive a
// long series of short progress messages. Lifetime byte totals alone would
// eventually solicit 64 future chunks after every such message.
type progressWindow struct {
	lastWrite uint32
	small     int
}

func (w *progressWindow) delivered(n, chunk int, writes uint32) {
	// Restore full read-ahead on the first substantial reply, including
	// when an upload stream switches to downloading a response body.
	if n*2 >= chunk || n == 0 || writes == w.lastWrite {
		w.small = 0
	} else {
		w.small = min(3, w.small+1)
	}
	w.lastWrite = writes
}

func (w *progressWindow) bound(window uint32) uint32 {
	if w.small >= 3 {
		return min(window, 2)
	}
	return window
}

func (s *Conn) prefetch() {
	defer close(s.reads)
	type completion struct {
		seq, epoch uint32
		readResult
	}
	results := make(chan completion, 64)
	pending := make(map[uint32]readResult, 64)
	active := make(map[uint32]bool, 64)
	waiting := make(map[uint32]uint32, 64)
	delivered, window := uint32(0), uint32(1)
	var progress progressWindow
	launch := func(seq, epoch uint32) {
		active[seq] = true
		go func() {
			// Polling belongs to the stream. A local Read timeout must not
			// turn an in-flight reply into a permanent EOF.
			ctx := s.ctx
			// Only the head of an idle stream keeps polling. Speculative future
			// chunks wait for progress before trying again, avoiding N*window
			// background polls on HTTP keepalive and upload-only connections.
			requestCtx := ctx
			if seq != epoch {
				// Speculation must not outlive a quiet transfer for seconds
				// while waiting in admission or retrying a lost future chunk.
				limited, stop := context.WithTimeout(ctx, 350*time.Millisecond)
				defer stop()
				requestCtx = limited
			}
			f := frame{Op: opRead, Stream: s.id, Seq: seq,
				Bulk: s.traffic.Load() >= 4096 && seq != epoch, wake: s.activityChannel}
			if s.client.Profile.ProtocolVersion == 4 && f.Bulk {
				// A queued speculative request may become the required head
				// before admission. Promote it in place; do not duplicate or
				// cancel a physical exchange that has already started.
				f.foreground = func() bool { return s.headSeq.Load() == seq }
			}
			b, err := s.client.rpcACK(requestCtx, f, s.group(seq, opRead), s.readSeq.Load, seq != epoch)
			if seq != epoch && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				err = errReadPending
			}
			results <- completion{seq, epoch, readResult{b, err}}
		}()
	}
	for {
		if window > 1 {
			window = uint32(s.window())
		}
		ahead := progress.bound(window)
		for seq := delivered; seq-delivered < ahead && seq-s.readSeq.Load() < 64; seq++ {
			if active[seq] {
				continue
			}
			if _, ok := pending[seq]; ok {
				continue
			}
			if epoch, ok := waiting[seq]; ok && epoch == delivered && seq != delivered {
				continue
			}
			launch(seq, delivered)
		}
		select {
		case <-s.readWake:
		case result := <-results:
			delete(active, result.seq)
			if errors.Is(result.e, errReadPending) {
				waiting[result.seq] = result.epoch
			} else {
				delete(waiting, result.seq)
				pending[result.seq] = result.readResult
				if result.e == nil && len(result.b) > 0 {
					s.client.markReader(s.id)
					window = uint32(s.window())
				}
			}
		case <-s.ctx.Done():
			return
		}
		for {
			result, ok := pending[delivered]
			if !ok {
				break
			}
			select {
			case s.reads <- result:
			case <-s.ctx.Done():
				return
			}
			if s.client.Profile.ProtocolVersion == 4 && s.client.Profile.Adaptive {
				progress.delivered(len(result.b), s.readSize, s.writeHead.Load())
				if progress.bound(window) < window && s.client.diagnostics.Load() {
					s.client.limitedReplies.Add(1)
				}
			}
			delete(pending, delivered)
			delete(waiting, delivered)
			delivered++
			if s.client.Profile.ProtocolVersion == 4 {
				s.headSeq.Store(delivered)
			}
			if result.e != nil {
				return
			}
		}
	}
}
func (s *Conn) Read(b []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if len(b) == 0 {
		return 0, nil
	}
	ctx, finish := s.readDeadline.begin(s.ctx)
	defer finish()
	if ctx.Err() != nil {
		return 0, operationError(ctx, ctx.Err())
	}
	if len(s.buffer) == 0 {
		select {
		case r, ok := <-s.reads:
			if s.ctx.Err() != nil {
				return 0, net.ErrClosed
			}
			if !ok {
				return 0, io.EOF
			}
			if r.e != nil {
				return 0, r.e
			}
			s.buffer = r.b
		case <-ctx.Done():
			return 0, operationError(ctx, ctx.Err())
		}
	}
	n := copy(b, s.buffer)
	s.buffer = s.buffer[n:]
	if len(s.buffer) == 0 {
		s.readSeq.Add(1)
		select {
		case s.readWake <- struct{}{}:
		default:
		}
	}
	s.client.downloaded.Add(uint64(n))
	s.readBytes.Add(uint64(n))
	s.traffic.Add(uint64(n))
	return n, nil
}
func (s *Conn) Write(b []byte) (written int, err error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if len(b) == 0 {
		return 0, nil
	}
	if s.writeErr != nil {
		return 0, s.writeErr
	}
	ctx, finish := s.writeDeadline.begin(s.ctx)
	defer finish()
	if ctx.Err() != nil {
		return 0, operationError(ctx, ctx.Err())
	}
	if len(b) > 1024 {
		s.client.activeUploads.Add(1)
		defer s.client.activeUploads.Add(-1)
	}
	s.notifyActivity()
	defer s.notifyActivity()
	capacity := s.client.uploadSize
	if capacity < 8 {
		return 0, fmt.Errorf("domain leaves insufficient upload capacity")
	}
	type completion struct {
		index, size int
		err         error
	}
	demand := s.queuedUpload(len(b))
	window := s.transferWindow(opWrite, demand)
	results := make(chan completion, largeUploadWindow)
	pending := make(map[int]completion, window)
	startSeq := s.writeSeq
	defer func() {
		if err != nil {
			err = operationError(ctx, err)
			// A dispatched chunk may already have reached the peer. Never
			// append new data after a gap or re-use its sequence number.
			if s.writeSeq != startSeq {
				s.writeErr = err
			}
		}
	}()
	next, acknowledged, completed, offset, total := 0, 0, 0, 0, 0
	for offset < len(b) || acknowledged < next {
		window = s.transferWindow(opWrite, demand)
		// A selective ACK frees a worker even when an earlier chunk is still
		// on a slower path. Retain the independent negotiated reorder bound.
		for offset < len(b) && next-completed < window && next-acknowledged < max(64, s.writeLimit) {
			size := min(capacity, len(b)-offset)
			data := append([]byte(nil), b[offset:offset+size]...)
			index, seq := next, s.writeSeq
			s.writeSeq++
			offset += size
			next++
			go func() {
				// Rev4.2 upload frames omit the selective-ACK (download-only, and
				// carried redundantly on opRead), keeping the RPC header at 7 bytes.
				f := frame{Op: opWrite, Stream: s.id, Seq: seq, Data: data, Bulk: demand || len(b) > 1024 && s.traffic.Load() >= 4096}
				if s.client.Profile.ProtocolVersion == 4 && f.Bulk {
					s.trackWrite(&f)
				}
				_, err := s.client.rpc(ctx, f, s.group(seq, opWrite))
				results <- completion{index, size, err}
			}()
		}
		select {
		case result := <-results:
			completed++
			pending[result.index] = result
		case <-ctx.Done():
			return total, ctx.Err()
		}
		for {
			result, ok := pending[acknowledged]
			if !ok {
				break
			}
			if result.err != nil {
				return total, result.err
			}
			delete(pending, acknowledged)
			acknowledged++
			s.writeHead.Store(startSeq + uint32(acknowledged))
			total += result.size
			s.client.uploaded.Add(uint64(result.size))
			s.traffic.Add(uint64(result.size))
		}
	}
	if s.queuedACK {
		// Selective acceptance allows the window to pass a missing packet, but
		// a successful Write still guarantees the full prefix left the server's
		// userspace queue. The barrier is never sent to a legacy server.
		if _, err := s.client.rpcACK(ctx, frame{Op: opFlush, Stream: s.id, Seq: s.writeSeq}, s.base, s.readSeq.Load); err != nil {
			return total, err
		}
	}
	return total, nil
}
func (s *Conn) CloseWrite() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writeErr != nil {
		return s.writeErr
	}
	op, finish := s.writeDeadline.begin(s.ctx)
	defer finish()
	ctx, cancel := context.WithTimeout(op, 10*time.Second)
	defer cancel()
	_, e := s.client.rpc(ctx, frame{Op: opHalfClose, Stream: s.id, Seq: s.writeSeq, Ack: s.readSeq.Load()}, s.base)
	if e != nil {
		return operationError(op, e)
	}
	s.writeErr = io.ErrClosedPipe
	return nil
}
func (s *Conn) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		s.client.forgetReader(s.id)
		s.client.streams.Add(-1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, _ = s.client.rpc(ctx, frame{Op: opClose, Stream: s.id, Ack: s.readSeq.Load()}, s.base)
		}()
	})
	return nil
}

type tunnelAddr struct{ network, address string }

func (a tunnelAddr) Network() string { return a.network }
func (a tunnelAddr) String() string  { return a.address }

func (s *Conn) LocalAddr() net.Addr  { return tunnelAddr{s.remote.network, "0.0.0.0:0"} }
func (s *Conn) RemoteAddr() net.Addr { return s.remote }

func (s *Conn) SetDeadline(t time.Time) error {
	if err := s.SetReadDeadline(t); err != nil {
		return err
	}
	return s.SetWriteDeadline(t)
}

func (s *Conn) SetReadDeadline(t time.Time) error {
	if s.ctx.Err() != nil {
		return net.ErrClosed
	}
	s.readDeadline.set(t)
	return nil
}

func (s *Conn) SetWriteDeadline(t time.Time) error {
	if s.ctx.Err() != nil {
		return net.ErrClosed
	}
	s.writeDeadline.set(t)
	return nil
}

func (s *Conn) activityChannel() <-chan struct{} {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	if s.activity == nil {
		s.activity = make(chan struct{})
	}
	return s.activity
}
func (s *Conn) notifyActivity() {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	if s.activity != nil {
		close(s.activity)
	}
	s.activity = make(chan struct{})
}

// The head can move while a primary is in flight. A timed-out chunk
// near the head of the reorder window can soon block that stream.
// Only its alternate may borrow a bounded repair slot, never a new primary.
func (s *Conn) trackWrite(f *frame) {
	seq := f.Seq
	f.foreground = func() bool { return s.writeHead.Load() == seq }
	f.repair = func() bool { return seq-s.writeHead.Load() < uint32(max(1, s.writeLimit/4)) }
}
