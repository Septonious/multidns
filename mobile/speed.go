package mobile

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Septonious/multidns/core"
)

// State belongs to the connected Engine, not an Activity. All access under mu.
type speedState struct {
	Active   *core.SpeedTestResult `json:"active,omitempty"`
	Download *core.SpeedTestResult `json:"download,omitempty"`
	Upload   *core.SpeedTestResult `json:"upload,omitempty"`
	Message  string                `json:"message,omitempty"`
	cancel   context.CancelFunc
	history  []core.SpeedTestResult
}

func (e *Engine) StartSpeedTest(direction string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if direction != "download" && direction != "upload" {
		return errors.New("choose upload or download")
	}
	if e.stopped || e.client == nil {
		return errors.New("connect before testing")
	}
	if e.speed.Active != nil {
		return errors.New("a test is already running")
	}
	c := e.client
	ctx, cancel := context.WithCancel(context.Background())
	e.speed.cancel = cancel
	e.speed.Message = ""
	e.speed.Active = &core.SpeedTestResult{Direction: direction, State: "preparing"}
	go func() {
		defer cancel()
		result := c.RunSpeedTest(ctx, direction, func(update core.SpeedTestResult) {
			e.mu.Lock()
			if ctx.Err() == nil {
				e.speed.Active = &update
			}
			e.mu.Unlock()
		})
		e.mu.Lock()
		defer e.mu.Unlock()
		e.speed.Active, e.speed.cancel = nil, nil
		if e.stopped || e.client != c {
			return
		}
		if ctx.Err() != nil {
			result.State, result.Mbps, result.Message = "stopped", 0, e.speed.Message
		}
		e.speed.Message = result.Message
		if result.State == "done" {
			if direction == "download" {
				e.speed.Download = &result
			} else {
				e.speed.Upload = &result
			}
		}
		if e.diagWanted {
			const retained = 8
			if len(e.speed.history) == retained {
				e.speed.history = e.speed.history[1:]
			}
			e.speed.history = append(e.speed.history, result)
		}
	}()
	return nil
}

func (e *Engine) stopSpeedLocked(reason string) {
	if e.speed.cancel != nil {
		e.speed.Message = reason
		e.speed.Active.State = "stopping"
		e.speed.cancel()
	}
}

func (e *Engine) CancelSpeedTest() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopSpeedLocked("Test stopped")
}

func (e *Engine) SpeedTestStatus() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	data, _ := json.Marshal(e.speed)
	return string(data)
}

func (e *Engine) speedHistoryLocked() []core.SpeedTestResult {
	history := append([]core.SpeedTestResult(nil), e.speed.history...)
	if e.diagWanted && e.speed.Active != nil {
		history = append(history, *e.speed.Active)
	}
	return history
}
