package lifecycle

import (
	"crypto/rand"
	"strconv"
	"sync"
)

// UpdateDomains identify snapshots to read again, never operation confirmations.
type UpdateDomains uint8

const (
	UpdateRuntime UpdateDomains = 1 << iota
	UpdateLogs
	UpdateInstance
	UpdatePreparation
	allUpdateDomains = UpdateRuntime | UpdateLogs | UpdateInstance | UpdatePreparation
)

// UpdateNotice contains no resource payload, private configuration, or log text.
// Sequence is a string so the transport never rounds a uint64 in JavaScript.
type UpdateNotice struct {
	ServerEpoch string   `json:"serverEpoch"`
	Domains     []string `json:"domains"`
	Sequence    string   `json:"-"`
}

func (n UpdateNotice) ID() string { return n.ServerEpoch + ":" + n.Sequence }

// updateNotifier has no goroutines, callbacks, I/O, or replay history. Its lock
// protects subscriptions and their pending bitsets; signals only wake readers.
type updateNotifier struct {
	mu          sync.Mutex
	epoch       string
	sequence    uint64
	closed      bool
	subscribers map[*UpdateSubscription]struct{}
}

type UpdateSubscription struct {
	owner    *updateNotifier
	wake     chan struct{}
	done     chan struct{}
	initial  UpdateNotice
	pending  UpdateDomains
	sequence uint64
	closed   bool
}

func newUpdateNotifier() *updateNotifier {
	return &updateNotifier{epoch: rand.Text(), subscribers: make(map[*UpdateSubscription]struct{})}
}

func updateNotice(epoch string, sequence uint64, domains UpdateDomains) UpdateNotice {
	names := make([]string, 0, 4)
	for _, domain := range []struct {
		bit  UpdateDomains
		name string
	}{{UpdateRuntime, "runtime"}, {UpdateLogs, "logs"}, {UpdateInstance, "instance"}, {UpdatePreparation, "preparation"}} {
		if domains&domain.bit != 0 {
			names = append(names, domain.name)
		}
	}
	return UpdateNotice{ServerEpoch: epoch, Sequence: strconv.FormatUint(sequence, 10), Domains: names}
}

func (n *updateNotifier) subscribe() *UpdateSubscription {
	n.mu.Lock()
	defer n.mu.Unlock()
	sub := &UpdateSubscription{
		owner: n, wake: make(chan struct{}, 1), done: make(chan struct{}),
		initial: updateNotice(n.epoch, n.sequence, allUpdateDomains),
	}
	if n.closed {
		sub.closed = true
		close(sub.done)
	} else {
		n.subscribers[sub] = struct{}{}
	}
	return sub
}

func (n *updateNotifier) publish(domains UpdateDomains) {
	domains &= allUpdateDomains
	if domains == 0 {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	n.sequence++
	for sub := range n.subscribers {
		sub.pending |= domains
		sub.sequence = n.sequence
		select {
		case sub.wake <- struct{}{}:
		default:
		}
	}
}

func (n *updateNotifier) close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	n.closed = true
	for sub := range n.subscribers {
		sub.closed = true
		close(sub.done)
		delete(n.subscribers, sub)
	}
}

// Initial must be sent as resync after registration, even on reconnect. It is
// independent of Take, so a concurrent mutation cannot erase the handshake.
func (s *UpdateSubscription) Initial() UpdateNotice {
	notice := s.initial
	notice.Domains = append([]string{}, notice.Domains...)
	return notice
}

func (s *UpdateSubscription) Wake() <-chan struct{} { return s.wake }
func (s *UpdateSubscription) Done() <-chan struct{} { return s.done }

// Take atomically consumes pending domains and the wake signal. A publish after
// this swap creates another wake; callers must never treat the channel as data.
func (s *UpdateSubscription) Take() (UpdateNotice, bool) {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	select {
	case <-s.wake:
	default:
	}
	if s.closed || s.pending == 0 {
		return UpdateNotice{}, false
	}
	domains := s.pending
	s.pending = 0
	return updateNotice(s.owner.epoch, s.sequence, domains), true
}

func (s *UpdateSubscription) Close() {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	delete(s.owner.subscribers, s)
	close(s.done)
	// wake is intentionally never closed, so publishers cannot send to a closed channel.
}

func (m *Manager) ServerEpoch() string { return m.updates.epoch }

func (m *Manager) SubscribeUpdates() *UpdateSubscription { return m.updates.subscribe() }

// CloseUpdates terminates streams before HTTP drain, and rejects later
// subscriptions. It does not touch provider connections or the game process.
func (m *Manager) CloseUpdates() {
	m.preparationUpdates.gate.Lock()
	defer m.preparationUpdates.gate.Unlock()
	m.mu.Lock()
	m.preparationUpdates.closed = true
	m.cancelPreparationUpdateLocked()
	m.mu.Unlock()
	m.updates.close()
}

// InvalidateInstance is a narrow mutation callback for services outside the
// Manager. It requests fresh authority/readiness; it never confirms a write or
// replaces a draft, and does not invent a runtime change when none was observed.
func (m *Manager) InvalidateInstance() {
	m.mu.Lock()
	m.observationGeneration++
	m.mu.Unlock()
	m.notifyUpdates(UpdateInstance)
	m.wakeObserver()
}

func (m *Manager) notifyUpdates(domains UpdateDomains) {
	if m.updates != nil {
		m.updates.publish(domains)
	}
}
