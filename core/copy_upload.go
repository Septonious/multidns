package core

import (
	"context"
	"io"
	"net"
	"time"
)

const uploadReadBlock = 32 << 10

// Keep the negotiated selective-ACK window moving across local TCP read
// boundaries. io.Copy's synchronous Write calls otherwise drain every ~32KiB
// batch before reading the next one, even when many resolvers have spare room.
// Source buffering is bounded to three 32KiB blocks (current, queued, reading);
// every actual DNS request still passes global/per-flow/per-path admission.
func (s *Conn) copyUpload(src net.Conn) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writeErr != nil {
		return 0, s.writeErr
	}
	ctx, cancel := s.writeDeadline.begin(s.ctx)
	if ctx.Err() != nil {
		defer cancel()
		return 0, operationError(ctx, ctx.Err())
	}
	// sourceBytes belongs to the reader until readerDone closes. The gauge
	// covers only bytes read by this proxy, including the read-ahead block.
	// External apps and the local TCP stack have their own queues.
	var sourceBytes, total int64
	blocks := make(chan readResult, 1)
	readerDone := make(chan struct{})
	stopReader := context.AfterFunc(ctx, func() { _ = src.SetReadDeadline(time.Now()) })
	defer func() {
		cancel()
		if stopReader() {
			_ = src.SetReadDeadline(time.Now())
		}
		<-readerDone
		s.client.proxyUploadPending.Add(total - sourceBytes)
	}()
	go func() {
		defer close(readerDone)
		for {
			b := make([]byte, uploadReadBlock)
			n, err := src.Read(b)
			if n > 0 {
				sourceBytes += int64(n)
				s.client.proxyUploadPending.Add(int64(n))
			}
			select {
			case blocks <- readResult{b[:n], err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	type completion struct {
		index, size int
		err         error
	}
	results := make(chan completion, largeUploadWindow)
	pending := make(map[int]completion)
	var block []byte
	var sourceErr error
	startSeq := s.writeSeq
	next, acknowledged, completed := 0, 0, 0
	active, demand := false, false
	setActive := func(on bool) {
		if active == on {
			return
		}
		active = on
		if !on {
			demand = false
		}
		if on {
			s.client.activeUploads.Add(1)
		} else {
			s.client.activeUploads.Add(-1)
		}
	}
	defer func() { setActive(false); s.notifyActivity() }()
	var stalled time.Time
	finishStall := func() {
		if !stalled.IsZero() {
			s.client.reorderWaitUS.Add(uint64(time.Since(stalled).Microseconds()))
			stalled = time.Time{}
		}
	}
	defer finishStall()
	for {
		if len(block) > 1024 {
			setActive(true)
		}
		// Draining ACKs without source bytes cannot dispatch another write.
		// Avoid taking the pool lock and walking every path in that case.
		window := 0
		if len(block) > 0 {
			window = s.transferWindow(opWrite, demand)
		}
		for len(block) > 0 && next-completed < window && next-acknowledged < max(64, s.writeLimit) {
			size := min(s.client.uploadSize, len(block))
			data := append([]byte(nil), block[:size]...)
			block = block[size:]
			index, seq := next, s.writeSeq
			next++
			s.writeSeq++
			bulk := active && (demand || s.traffic.Load() >= 4096)
			go func() {
				// opWrite carries no selective-ACK in Rev4.2: it only ever acked the
				// download direction, which the continuous opRead flow already covers,
				// so leaving it off keeps every upload query at the 7-byte RPC header.
				f := frame{Op: opWrite, Stream: s.id, Seq: seq, Data: data, Bulk: bulk}
				if s.client.Profile.ProtocolVersion == 4 && f.Bulk {
					s.trackWrite(&f)
				}
				_, err := s.client.rpc(ctx, f, s.base)
				results <- completion{index, size, err}
			}()
		}
		if sourceErr != nil && len(block) == 0 && acknowledged == next {
			if sourceErr == io.EOF {
				return total, nil
			}
			return total, sourceErr
		}
		if completed == next && len(block) == 0 {
			setActive(false)
		}
		// Only count stalls when bytes and worker credit are both available.
		// Durations sum over streams, so they can exceed wall time.
		if len(block) > 0 && next-completed < window && next-acknowledged >= max(64, s.writeLimit) && s.client.diagnostics.Load() {
			if stalled.IsZero() {
				stalled = time.Now()
				s.client.reorderWaits.Add(1)
			}
		} else {
			finishStall()
		}
		var input <-chan readResult
		if len(block) == 0 && sourceErr == nil {
			input = blocks
		}
		select {
		case result := <-results:
			completed++
			pending[result.index] = result
		case result := <-input:
			block, sourceErr = result.b, result.e
			demand = demand || s.queuedUpload(len(block))
			if len(block) > 0 {
				s.notifyActivity()
			}
		case <-ctx.Done():
			return total, ctx.Err()
		}
		before := total
		for {
			r, ok := pending[acknowledged]
			if !ok {
				break
			}
			if r.err != nil {
				s.accountUpload(total - before)
				return total, r.err
			}
			delete(pending, acknowledged)
			acknowledged++
			s.writeHead.Store(startSeq + uint32(acknowledged))
			total += int64(r.size)
		}
		s.accountUpload(total - before)
	}
}

func (s *Conn) accountUpload(n int64) {
	if n > 0 {
		s.client.proxyUploadPending.Add(-n)
		s.client.uploaded.Add(uint64(n))
		s.traffic.Add(uint64(n))
	}
}
