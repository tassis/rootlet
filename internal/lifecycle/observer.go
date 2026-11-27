package lifecycle

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/tassis/rootlet/internal/provider"
)

const (
	observationInterval = 2 * time.Second
	observationTimeout  = 2 * time.Second
	metadataInterval    = 30 * time.Second
)

var (
	errObservationStale = errors.New("runtime changed during observation")
	errObserverClosed   = errors.New("runtime observer is closed")
)

// A failed but committed observation is different from an inapplicable result.
// RCON being unavailable must not prevent an offline server from starting.
type observationFailure struct{ cause error }

func (e *observationFailure) Error() string { return e.cause.Error() }
func (e *observationFailure) Unwrap() error { return e.cause }

// Capabilities are fixed per kind for the Manager lifetime. Revision and the
// private settings value also fence external edits; none of this key is public.
type observationKey struct {
	generation uint64
	kind       string
	revision   string
	settings   provider.ConsoleSettings
}

type observationSelection struct {
	key      observationKey
	token    uint64
	services provider.Services
	skip     bool
	stale    bool
}

type observationFlight struct {
	key    observationKey
	token  uint64
	ticket uint64
	done   chan struct{}
	err    error
}

type runtimeObserver struct {
	manager   *Manager
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	captureMu sync.Mutex
	flight    *observationFlight
	last      *observationFlight
	ticket    uint64
	closed    bool
	started   bool
	loopDone  chan struct{}
	wake      chan struct{}
}

func newRuntimeObserver(manager *Manager) *runtimeObserver {
	ctx, cancel := context.WithCancel(context.Background())
	return &runtimeObserver{manager: manager, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1)}
}

func (m *Manager) captureObservation() observationSelection {
	// Serialize the complete external read + registration. Otherwise an older
	// reader could finish late and register an obsolete key as the newest one.
	m.observer.captureMu.Lock()
	defer m.observer.captureMu.Unlock()
	m.mu.Lock()
	selection := observationSelection{key: observationKey{generation: m.observationGeneration}}
	owned, services := m.cmd != nil, m.game
	selection.skip = m.status == "preparing" || m.status == "stopping"
	m.mu.Unlock()
	if selection.skip {
		return selection // Never wait for preparation's instance mutation gate.
	}
	document, state, err := m.instanceStore.Load()
	selection.key.revision = state.Revision
	if !owned {
		services = provider.Services{}
		if err == nil {
			services, _ = m.servicesFor(document.Definition.Kind)
		}
	}
	selection.services = services
	selection.key.kind = services.Kind
	if services.Console != nil {
		selection.key.settings = services.Console.Settings()
	}
	m.mu.Lock()
	changed := false
	selection.stale = m.observationGeneration != selection.key.generation
	if !selection.stale && m.observationKey != selection.key {
		m.observationKey = selection.key
		m.observationKeyToken++
	}
	selection.token = m.observationKeyToken
	if !selection.stale && (m.metadataKind != selection.key.kind || m.metadataRevision != selection.key.revision) {
		m.metadataKind, m.metadataRevision = selection.key.kind, selection.key.revision
		changed = m.maxPlayers != 20
		m.maxPlayers = 20 // A new provider/revision must not inherit the previous capacity.
	}
	m.mu.Unlock()
	if changed {
		m.notifyUpdates(UpdateRuntime)
	}
	return selection
}

// FreshObservation starts or joins one bounded query, even without a periodic
// observer. Waiters may leave independently; they never own the shared context.
// A different key waits for the one current flight and then recaptures the
// latest desired key, rather than spawning a goroutine for every stale key.
func (m *Manager) FreshObservation(ctx context.Context) error {
	o := m.observer
	o.mu.Lock()
	if o.closed || o.ctx.Err() != nil {
		o.mu.Unlock()
		return errObserverClosed
	}
	o.ticket++
	requested := o.ticket
	o.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		selection := m.captureObservation()
		if selection.stale {
			return errObservationStale
		}
		if selection.skip {
			return nil
		}
		o.mu.Lock()
		if o.closed || o.ctx.Err() != nil {
			o.mu.Unlock()
			return errObserverClosed
		}
		// A waiter for a replaced key can use the shared query which began
		// after it arrived, even if another waiter consumed its completion first.
		if o.last != nil && o.last.ticket >= requested && o.last.key == selection.key && o.last.token == selection.token {
			err := o.last.err
			o.mu.Unlock()
			return err
		}
		flight := o.flight
		if flight == nil {
			flight = &observationFlight{key: selection.key, token: selection.token, ticket: o.ticket, done: make(chan struct{})}
			o.flight = flight
			queryCtx, cancel := context.WithTimeout(o.ctx, observationTimeout)
			go func() {
				defer cancel()
				err := m.observeConsole(queryCtx, selection)
				o.mu.Lock()
				flight.err = err
				o.flight = nil
				o.last = flight
				close(flight.done)
				o.mu.Unlock()
			}()
		}
		matching := flight.key == selection.key && flight.token == selection.token
		o.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-flight.done:
			if matching {
				return flight.err
			}
		}
	}
}

func (m *Manager) preflightObservation(ctx context.Context) error {
	err := m.FreshObservation(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var unavailable *observationFailure
	if errors.As(err, &unavailable) {
		return nil // Fresh failure is committed; existing offline policy still applies.
	}
	return err
}

// StartObserver starts exactly one periodic owner, independently of subscribers.
// Constructors remain goroutine-free; app startup and tests opt in explicitly.
func (m *Manager) StartObserver(ctx context.Context) error {
	o := m.observer
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed || o.ctx.Err() != nil {
		return errObserverClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.started {
		return nil
	}
	o.started = true
	o.loopDone = make(chan struct{})
	stop := context.AfterFunc(ctx, o.cancel)
	go func() {
		defer close(o.loopDone)
		defer stop()
		o.run()
	}()
	return nil
}

// StopObserver cancels observations, but never closes a Console still shared by
// HTTP actions. The application closes those connections after handlers drain.
func (m *Manager) StopObserver(ctx context.Context) error {
	o := m.observer
	o.mu.Lock()
	o.closed = true
	o.cancel()
	loopDone := o.loopDone
	var queryDone <-chan struct{}
	if o.flight != nil {
		queryDone = o.flight.done
	}
	o.mu.Unlock()
	for _, done := range []<-chan struct{}{loopDone, queryDone} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		default:
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return nil
}

func (m *Manager) wakeObserver() {
	if m.observer != nil {
		select {
		case m.observer.wake <- struct{}{}:
		default:
		}
	}
}

func observationDelay(failures int) time.Duration {
	if failures > 4 {
		return 30 * time.Second
	}
	if failures == 0 {
		return observationInterval
	}
	return observationInterval << (failures - 1)
}

func (o *runtimeObserver) run() {
	timer := time.NewTimer(0)
	metadata := time.NewTimer(0)
	defer timer.Stop()
	defer metadata.Stop()
	failures := 0
	for {
		select {
		case <-o.ctx.Done():
			return
		case <-metadata.C:
			o.manager.refreshRuntimeMetadata()
			metadata.Reset(metadataInterval)
			continue
		case <-o.wake:
			failures = 0 // A new launch/configuration should not inherit old backoff.
			o.manager.refreshRuntimeMetadata()
		case <-timer.C:
		}
		if err := o.manager.FreshObservation(o.ctx); err != nil {
			if o.ctx.Err() != nil {
				return
			}
			if failures < 5 {
				failures++
			}
		} else {
			failures = 0
		}
		timer.Reset(observationDelay(failures))
	}
}

func (m *Manager) refreshRuntimeMetadata() {
	selected := m.captureObservation()
	if selected.skip || selected.stale {
		return
	}
	maximum := 20
	if selected.services.Launch != nil {
		if inspected := selected.services.Launch.Inspect().MaxPlayers; inspected > 0 {
			maximum = inspected
		}
	}
	if current := m.captureObservation(); current.skip || current.stale || current.key != selected.key || current.token != selected.token {
		return
	}
	m.commitRuntimeMetadata(selected, maximum)
}

func (m *Manager) commitRuntimeMetadata(selected observationSelection, maximum int) {
	m.mu.Lock()
	changed := m.observationGeneration == selected.key.generation && m.observationKeyToken == selected.token && m.observationKey == selected.key && m.maxPlayers != maximum
	if changed {
		m.maxPlayers = maximum
	}
	m.mu.Unlock()
	if changed {
		m.notifyUpdates(UpdateRuntime)
	}
}
