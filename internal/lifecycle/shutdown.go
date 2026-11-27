package lifecycle

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"
)

// ErrShutdownIncomplete means process ownership/cleanup is not confirmed. Shared
// services must not be closed as though the game has fully stopped.
var ErrShutdownIncomplete = errors.New("owned process shutdown is incomplete")

const shutdownReapTimeout = 5 * time.Second

type processCompletion struct {
	done chan struct{}
	err  error // Published by closing done, after the only Handle.Wait call.
}

// Shutdown stops only the captured owned process and awaits its complete reap.
// The application must seal admission and drain actions first, so a late Start
// cannot create another process. Callers must serialize terminal operations.
func (m *Manager) Shutdown(ctx context.Context) error {
	return m.shutdown(ctx, nil)
}

// signal is a private fault seam; production always uses the captured
// handle, never a PID looked up again after grace has elapsed.
func (m *Manager) shutdown(ctx context.Context, signal func(bool) error) error {
	m.mu.Lock()
	cmd, completion, input := m.cmd, m.processCompletion, m.stdin
	stopping := m.status == "stopping"
	var request stopRequest
	if cmd != nil && !stopping {
		request, _ = m.beginStopLocked()
	}
	deadline := m.stopDeadline
	if deadline.IsZero() {
		deadline = time.Now().Add(stopPolicyTimeout(m.stopPolicy))
	}
	m.mu.Unlock()
	if cmd == nil {
		if completion == nil {
			return nil
		}
		select {
		case <-completion.done:
			if completion.err != nil {
				return errors.Join(ErrShutdownIncomplete, completion.err)
			}
			return nil
		default:
		}
		select {
		case <-completion.done:
			if completion.err != nil {
				return errors.Join(ErrShutdownIncomplete, completion.err)
			}
			return nil
		case <-ctx.Done():
			return errors.Join(ErrShutdownIncomplete, ctx.Err())
		}
	}
	if completion == nil {
		return errors.Join(ErrShutdownIncomplete, errors.New("owned process has no completion record"))
	}
	if signal == nil {
		signal = cmd.Signal
	}
	request.signal = signal

	grace, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var forceOnce sync.Once
	var forceErr error
	forced := false
	forcedSignal := make(chan struct{})
	force := func() {
		forceOnce.Do(func() {
			select {
			case <-completion.done:
				return
			default:
			}
			// Close even if signaling fails: a full unread stdin pipe must not
			// leave the synchronous stop dispatcher blocked indefinitely.
			if input != nil {
				if err := input.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
					forceErr = errors.Join(forceErr, err)
				}
			}
			forced = true
			close(forcedSignal)
			m.logs.Append("[Rootlet] Shutdown is forcing owned process termination")
			// Handle signaling is an OS ownership operation, not provider I/O.
			// It serializes with bounded ownership cleanup in Handle.Wait.
			forceErr = errors.Join(forceErr, signal(true))
		})
	}
	forceDone := make(chan struct{})
	stopForce := context.AfterFunc(grace, func() { defer close(forceDone); force() })
	joinForce := func() {
		if !stopForce() {
			<-forceDone
		}
	}
	var stopErr error
	if !stopping && grace.Err() == nil {
		m.notifyUpdates(UpdateRuntime)
		stopErr = m.dispatchStop(grace, request, false)
		if stopErr != nil {
			force()
		}
	}
	select {
	case <-completion.done:
	case <-forcedSignal:
	case <-grace.Done():
		force()
	}
	joinForce()
	// Force cleanup is deliberately bounded independently of the grace/caller
	// deadline: returning immediately on cancellation could orphan the process.
	if forced {
		reap, stop := context.WithTimeout(context.Background(), shutdownReapTimeout)
		defer stop()
		select {
		case <-completion.done:
		case <-reap.Done():
			return errors.Join(ErrShutdownIncomplete, stopErr, forceErr, grace.Err(), reap.Err())
		}
	}
	if completion.err != nil {
		return errors.Join(ErrShutdownIncomplete, completion.err, stopErr, forceErr)
	}
	if forced {
		return errors.Join(errors.New("owned process required forced shutdown"), grace.Err(), stopErr, forceErr)
	}
	return nil
}
