package core

import (
	"context"
	"fmt"
	"time"
)

const (
	DefaultLimitMbps        = 15
	MaxLimitMbps            = 100
	bytesPerMbps            = 1_000_000 / 8
	directionBytesPerSecond = DefaultLimitMbps * bytesPerMbps
)

func ValidateThroughputLimits(download, upload int) error {
	if download < 1 || download > MaxLimitMbps || upload < 1 || upload > MaxLimitMbps {
		return fmt.Errorf("download and upload limits must each be 1..%d Mbps", MaxLimitMbps)
	}
	return nil
}

// SetThroughputLimits changes both admission clocks and ordered delivery as
// one operation. Outstanding exchanges keep their leases. Existing token
// balances are preserved up to the new burst, even on repeated settings saves.
func (c *Client) SetThroughputLimits(download, upload int) error {
	if err := ValidateThroughputLimits(download, upload); err != nil {
		return err
	}
	if c.Profile.ProtocolVersion != 4 {
		return fmt.Errorf("throughput limits require Rev4")
	}
	c.adaptiveMu.Lock()
	c.deliveryMu.Lock()
	now := time.Now()
	c.txPacer.setLimit(now, upload)
	c.rxPacer.setLimit(now, download)
	c.delivery.setLimit(now, download)
	c.deliveryMu.Unlock()
	c.wakeAdmissionsLocked()
	c.adaptiveMu.Unlock()
	return nil
}

// Each client has independent clocks for upload payload and the reply bytes
// solicited by read requests. Allow a few milliseconds of batching for timer
// granularity. Idle time cannot accrue a larger burst.
const directionBurst = directionBytesPerSecond * 3 / 1000

type directionPacer struct {
	at, wakeAt time.Time
	bytes      float64
	mbps       int
	delayed    uint64
}

func (p *directionPacer) limit() int {
	if p.mbps == 0 {
		return DefaultLimitMbps
	}
	return p.mbps
}

func (p *directionPacer) rate() float64 { return float64(p.limit() * bytesPerMbps) }

func (p *directionPacer) burst() float64 {
	// At low rates the bucket must still hold a whole data chunk, the
	// foreground reserve and a timer tick. Otherwise bulk would never run.
	return max(3*p.rate()/1000, 2*chunkSize+p.rate()/1000)
}

func (p *directionPacer) setLimit(now time.Time, mbps int) {
	if p.mbps == mbps {
		return
	}
	if !p.at.IsZero() {
		p.refill(now)
	}
	p.mbps = mbps
	p.bytes = min(p.bytes, p.burst())
	p.wakeAt = time.Time{}
}

func (p *directionPacer) refill(now time.Time) {
	if p.at.IsZero() {
		p.bytes = p.burst()
	} else {
		p.bytes = min(p.burst(), p.bytes+now.Sub(p.at).Seconds()*p.rate())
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
		return max(time.Millisecond, time.Duration(missing/p.rate()*float64(time.Second)))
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
