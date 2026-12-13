package core

import (
	"context"
	"time"
)

const directionBytesPerSecond = 15_000_000 / 8

// Each client has independent clocks for upload payload and the reply bytes
// solicited by read requests. Allow a few milliseconds of batching for timer
// granularity. Idle time cannot accrue a larger burst.
const directionBurst = directionBytesPerSecond * 3 / 1000

type directionPacer struct {
	at, wakeAt time.Time
	bytes      float64
	delayed    uint64
}

func (p *directionPacer) refill(now time.Time) {
	if p.at.IsZero() {
		p.bytes = directionBurst
	} else {
		p.bytes = min(directionBurst, p.bytes+now.Sub(p.at).Seconds()*directionBytesPerSecond)
	}
	p.at = now
}

func (p *directionPacer) wait(now time.Time, bytes int, bulk bool) time.Duration {
	p.refill(now)
	need := bytes
	if bulk {
		need += chunkSize // reserve room for an ordered head or a small write
	}
	if missing := float64(need) - p.bytes; missing > 0 {
		return max(time.Millisecond, time.Duration(missing/directionBytesPerSecond*float64(time.Second)))
	}
	return 0
}

func (c *Client) directionPacer(op byte) *directionPacer {
	if c.Profile.ProtocolVersion == 4 {
		switch op {
		case opRead:
			return &c.rxPacer
		case opWrite:
			return &c.txPacer
		}
	}
	return nil
}

// Non-adaptive profiles retain their resolver selection. Charge each physical
// data attempt before it takes an exchange slot.
func (c *Client) waitDirection(ctx context.Context, op byte, bytes int, bulk bool) error {
	p := c.directionPacer(op)
	if p == nil || bytes == 0 {
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.adaptiveMu.Lock()
		delay := p.wait(time.Now(), bytes, bulk)
		if delay == 0 {
			p.bytes -= float64(bytes)
			c.adaptiveMu.Unlock()
			return nil
		}
		if c.diagnostics.Load() {
			p.delayed++
		}
		c.adaptiveMu.Unlock()

		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

// Replies requested on different paths can bunch up behind a missing chunk.
// Smooth ordered delivery across streams without holding a resolver lease or
// consuming the request budget twice. A Read consumes at most one chunk.
func (s *Conn) waitDelivery(n int) error {
	c := s.client
	bulk := n >= chunkSize/2 && s.readBytes.Load() >= 4096
	var ctx context.Context
	for {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		c.deliveryMu.Lock()
		delay := c.delivery.wait(time.Now(), n, bulk)
		if delay == 0 {
			c.delivery.bytes -= float64(n)
		} else if c.diagnostics.Load() {
			c.delivery.delayed++
		}
		c.deliveryMu.Unlock()
		if delay == 0 {
			return nil
		}
		if ctx == nil {
			var cancel context.CancelFunc
			ctx, cancel = s.opContext(true)
			defer cancel()
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}
