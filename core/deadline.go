package core

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"time"
)

// Each direction serializes its operations. SetDeadline can change the
// deadline of the current operation without ending the underlying stream.
type operationDeadline struct {
	mu     sync.Mutex
	at     time.Time
	timer  *time.Timer
	cancel context.CancelCauseFunc
}

func (d *operationDeadline) set(at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.at = at
	d.armLocked()
}

func (d *operationDeadline) begin(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	d.mu.Lock()
	d.cancel = cancel
	d.armLocked()
	d.mu.Unlock()
	return ctx, func() {
		d.mu.Lock()
		d.cancel = nil
		d.armLocked()
		d.mu.Unlock()
		cancel(context.Canceled)
	}
}

func (d *operationDeadline) armLocked() {
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	if d.cancel == nil || d.at.IsZero() {
		return
	}
	wait := time.Until(d.at)
	if wait <= 0 {
		d.cancel(os.ErrDeadlineExceeded)
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(wait, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		// Stop may have raced an expired timer on a previous operation.
		if d.timer == timer {
			d.cancel(os.ErrDeadlineExceeded)
		}
	})
	d.timer = timer
}

func operationError(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), os.ErrDeadlineExceeded) {
		return os.ErrDeadlineExceeded
	}
	if ctx.Err() != nil {
		return net.ErrClosed
	}
	return err
}
