package direct

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// Client is one datagram association. Send and Receive may run concurrently;
// calls in each direction are serialized. Reconnect with a fresh Client after
// a network change or idle expiry.
type Client struct {
	conn *net.UDPConn
	id sessionID
	limit int
	txMu, rxMu sync.Mutex
	tx, rx authenticator
	seq uint32
	window replayWindow
	sendBuf, receiveBuf []byte
	invalid, replay, oversize atomic.Uint64
}

type ClientSnapshot struct { Invalid, Replay, Oversize uint64 }

func DialUDP(endpoint netip.AddrPort, user UserID, key Key, maxPayload int) (*Client, error) {
	if !endpoint.IsValid() || endpoint.Port() == 0 || endpoint.Addr().IsUnspecified() ||
		endpoint.Addr().IsMulticast() || !user.valid() || key == (Key{}) ||
		maxPayload < 1 || maxPayload > MaxPayloadSize {
		return nil, errors.New("invalid direct client configuration")
	}
	var raw [8]byte
	var id uint64
	for id == 0 {
		if _, err := rand.Read(raw[:]); err != nil { return nil, err }
		id = binary.BigEndian.Uint64(raw[:])
	}
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(endpoint))
	if err != nil { return nil, err }
	if err := tuneSocket(conn); err != nil { conn.Close(); return nil, err }
	return &Client{
		conn: conn, id: sessionID{user, id}, limit: maxPayload,
		tx: newAuthenticator(key), rx: newAuthenticator(key),
		sendBuf: make([]byte, HeaderSize+maxPayload),
		receiveBuf: make([]byte, HeaderSize+maxPayload+1),
	}, nil
}

func (c *Client) Close() error { return c.conn.Close() }
func (c *Client) SetReadDeadline(t time.Time) error { return c.conn.SetReadDeadline(t) }
func (c *Client) Snapshot() ClientSnapshot {
	return ClientSnapshot{c.invalid.Load(), c.replay.Load(), c.oversize.Load()}
}

func (c *Client) Send(payload []byte) error {
	if len(payload) > c.limit { c.oversize.Add(1); return errors.New("datagram exceeds payload limit") }
	c.txMu.Lock()
	defer c.txMu.Unlock()
	if err := nextSequence(&c.seq); err != nil { return err }
	p := c.sendBuf[:HeaderSize+len(payload)]
	copy(p[HeaderSize:], payload)
	c.tx.sign(p, clientToServer, c.id, c.seq, time.Now())
	if err := c.conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil { return err }
	_, err := c.conn.Write(p)
	return err
}

// Receive copies a whole authenticated datagram. Invalid or duplicate
// packets are discarded until the read deadline or a valid reply.
func (c *Client) Receive(dst []byte) (int, error) {
	if len(dst) < c.limit { return 0, errors.New("receive buffer smaller than payload limit") }
	c.rxMu.Lock()
	defer c.rxMu.Unlock()
	for {
		n, err := c.conn.Read(c.receiveBuf)
		if err != nil { return 0, err }
		p := c.receiveBuf[:n]
		if n > HeaderSize+c.limit { c.oversize.Add(1); continue }
		if n < HeaderSize || packetSession(p) != c.id { c.invalid.Add(1); continue }
		seq, err := c.rx.verify(p, serverToClient, time.Now())
		if err != nil { c.invalid.Add(1); continue }
		if !c.window.accept(seq) { c.replay.Add(1); continue }
		return copy(dst, p[HeaderSize:]), nil
	}
}
