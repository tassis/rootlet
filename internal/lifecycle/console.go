package lifecycle

import (
	"context"
	"time"
)

const rconRefreshInterval = 1500 * time.Millisecond

func (m *Manager) Refresh(ctx context.Context) {
	m.mu.Lock()
	preparing := m.status == "preparing"
	m.mu.Unlock()
	if preparing {
		return
	}
	services := m.observationServices()
	if services.Console == nil {
		m.mu.Lock()
		m.rcon = RCONStatus{}
		m.players = []string{}
		if m.cmd == nil {
			m.status = "offline"
			m.stopDeadline = time.Time{}
		} else if m.status == "starting" {
			m.status = "online"
		}
		m.mu.Unlock()
		return
	}
	now := time.Now()
	m.mu.Lock()
	if now.Sub(m.lastRCONCheck) < rconRefreshInterval {
		m.mu.Unlock()
		return
	}
	m.lastRCONCheck = now
	m.mu.Unlock()

	settings := services.Console.Settings()
	if !settings.Enabled {
		_ = services.Console.Close()
		m.mu.Lock()
		m.rcon = RCONStatus{}
		m.players = []string{}
		if m.cmd != nil && m.status == "starting" {
			m.status = "online"
		} else if m.cmd == nil && m.status == "stopping" {
			m.status = "offline"
			m.stopDeadline = time.Time{}
		}
		m.mu.Unlock()
		return
	}

	status := RCONStatus{
		Enabled:   true,
		Address:   settings.Address,
		LastCheck: now.UTC().Format(time.RFC3339),
	}
	if settings.Password == "" {
		_ = services.Console.Close()
		status.LastError = "rcon.password is empty"
		m.updateRCONFailure(status)
		return
	}

	observation, err := services.Console.Query(ctx, settings)
	if err != nil {
		status.LastError = err.Error()
		m.updateRCONFailure(status)
		return
	}

	status.Connected = true
	status.PlayerCount = observation.PlayerCount
	status.MaxPlayers = observation.MaxPlayers
	status.LastError = observation.Warning
	m.mu.Lock()
	m.rcon = status
	if m.status != "stopping" {
		m.status = "online"
	} else if m.cmd == nil && !m.stopDeadline.IsZero() && !now.Before(m.stopDeadline) {
		m.status = "online"
		m.stopDeadline = time.Time{}
	}
	if observation.Players != nil {
		m.players = observation.Players
	}
	m.mu.Unlock()
}

func (m *Manager) updateRCONFailure(status RCONStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rcon = status
	m.players = []string{}
	if m.cmd == nil {
		m.status = "offline"
		m.stopDeadline = time.Time{}
	} else if m.status != "stopping" {
		m.status = "starting"
	}
}
