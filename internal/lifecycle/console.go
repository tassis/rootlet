package lifecycle

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/tassis/rootlet/internal/provider"
)

// Refresh is the explicit compatibility entry, not part of Runtime reads.
func (m *Manager) Refresh(ctx context.Context) { _ = m.FreshObservation(ctx) }

func (m *Manager) observeConsole(ctx context.Context, selected observationSelection) error {
	settings := selected.key.settings
	status := RCONStatus{}
	observation := provider.ConsoleObservation{}
	var queryErr error
	if selected.services.Console != nil && settings.Enabled {
		status.Enabled = true
		status.Address = settings.Address
		status.LastCheck = time.Now().UTC().Format(time.RFC3339)
		if settings.Password == "" {
			queryErr = errors.New("rcon.password is empty")
		} else {
			observation, queryErr = selected.services.Console.Query(ctx, settings)
		}
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err() // Owner shutdown must not publish a fake connection failure.
			}
			queryErr = ctx.Err()
		}
		if queryErr != nil {
			status.LastError = queryErr.Error()
		} else {
			status.Connected = true
			status.PlayersKnown = observation.Players != nil
			status.LastError = observation.Warning
			if status.PlayersKnown {
				status.PlayerCount, status.MaxPlayers = observation.PlayerCount, observation.MaxPlayers
			}
		}
	}
	current := m.captureObservation()
	if current.skip || current.stale || current.key != selected.key || current.token != selected.token {
		return errObservationStale
	}
	return m.commitConsoleObservation(ctx, selected, status, observation, queryErr)
}

func (m *Manager) commitConsoleObservation(ctx context.Context, selected observationSelection, status RCONStatus, observation provider.ConsoleObservation, queryErr error) error {
	m.mu.Lock()
	if ctx.Err() == context.Canceled || m.observationGeneration != selected.key.generation || m.observationKeyToken != selected.token || m.observationKey != selected.key || m.status == "preparing" || m.status == "stopping" {
		m.mu.Unlock()
		return errObservationStale
	}
	previousStatus, previousRCON, previousPlayers := m.status, m.rcon, m.players
	m.rcon = status
	m.players = []string{}
	if status.PlayersKnown {
		m.players = append(m.players, observation.Players...)
	}
	switch {
	case !status.Enabled:
		if m.cmd == nil {
			m.status = "offline"
			m.stopDeadline = time.Time{}
		} else if m.status == "starting" {
			m.status = "online"
		}
	case status.Connected:
		m.status = "online"
	case m.cmd == nil:
		m.status = "offline"
		m.stopDeadline = time.Time{}
	default:
		m.status = "starting"
	}
	previousRCON.LastCheck = ""
	visibleRCON := status
	visibleRCON.LastCheck = ""
	changed := previousStatus != m.status || previousRCON != visibleRCON || !slices.Equal(previousPlayers, m.players)
	m.mu.Unlock()
	if changed {
		m.notifyUpdates(UpdateRuntime)
	}
	if queryErr != nil {
		return &observationFailure{cause: queryErr}
	}
	return nil
}
