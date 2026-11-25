package minecraft

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const rconRefreshInterval = 1500 * time.Millisecond

var listPattern = regexp.MustCompile(`(?i)(\d+)\s+of\s+a\s+max\s+of\s+(\d+)\s+players?\s+online\s*:?\s*(.*)$`)

type rconConnectionSettings struct {
	enabled  bool
	address  string
	password string
}

func (m *Manager) Refresh(ctx context.Context) {
	m.mu.Lock()
	preparing := m.status == "preparing"
	m.mu.Unlock()
	if preparing {
		return
	}
	if !m.rconCapable(ctx) {
		_ = m.rconClient.Close()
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

	settings := m.rconSettings()
	if !settings.enabled {
		_ = m.rconClient.Close()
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
		Address:   settings.address,
		LastCheck: now.UTC().Format(time.RFC3339),
	}
	if settings.password == "" {
		_ = m.rconClient.Close()
		status.LastError = "rcon.password is empty"
		m.updateRCONFailure(status)
		return
	}

	response, err := m.executeRCON(ctx, settings, "list")
	if err != nil {
		status.LastError = err.Error()
		m.updateRCONFailure(status)
		return
	}

	players, count, maximum, parseErr := parsePlayerList(response)
	status.Connected = true
	status.PlayerCount = count
	status.MaxPlayers = maximum
	if parseErr != nil {
		status.LastError = parseErr.Error()
	}
	m.mu.Lock()
	m.rcon = status
	if m.status != "stopping" {
		m.status = "online"
	} else if m.cmd == nil && !m.stopDeadline.IsZero() && !now.Before(m.stopDeadline) {
		m.status = "online"
		m.stopDeadline = time.Time{}
	}
	if parseErr == nil {
		m.players = players
	}
	m.mu.Unlock()
}

func (m *Manager) rconCapable(_ context.Context) bool {
	m.mu.Lock()
	owned := m.cmd != nil
	minecraftKind := m.minecraftKind
	m.mu.Unlock()
	if owned {
		return minecraftKind
	}
	document, _, err := m.instanceStore.Load()
	return err == nil && document.Definition.Kind == DriverID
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

func (m *Manager) rconSettings() rconConnectionSettings {
	properties, _ := readProperties(filepath.Join(m.root, "server.properties"))

	enabled := strings.EqualFold(properties["enable-rcon"], "true")
	password := properties["rcon.password"]
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(intProperty(properties, "rcon.port", 25575)))
	return rconConnectionSettings{enabled: enabled, address: address, password: password}
}

func (m *Manager) executeRCON(ctx context.Context, settings rconConnectionSettings, command string) (string, error) {
	return m.rconClient.Execute(ctx, settings.address, settings.password, command)
}

func (m *Manager) updatePlayerList(response string) {
	players, count, maximum, err := parsePlayerList(response)
	if err != nil {
		return
	}
	m.mu.Lock()
	m.players = players
	m.rcon.PlayerCount = count
	m.rcon.MaxPlayers = maximum
	m.mu.Unlock()
}

func parsePlayerList(response string) ([]string, int, int, error) {
	cleaned := stripMinecraftFormatting(strings.TrimSpace(response))
	matches := listPattern.FindStringSubmatch(cleaned)
	if len(matches) != 4 {
		return nil, 0, 0, fmt.Errorf("unrecognized player list response: %q", cleaned)
	}
	count, _ := strconv.Atoi(matches[1])
	maximum, _ := strconv.Atoi(matches[2])
	players := []string{}
	if names := strings.TrimSpace(matches[3]); names != "" {
		for _, name := range strings.Split(names, ",") {
			if name = strings.TrimSpace(name); name != "" {
				players = append(players, name)
			}
		}
	}
	return players, count, maximum, nil
}

func stripMinecraftFormatting(value string) string {
	runes := []rune(value)
	result := make([]rune, 0, len(runes))
	for index := 0; index < len(runes); index++ {
		if runes[index] == '§' && index+1 < len(runes) {
			index++
			continue
		}
		result = append(result, runes[index])
	}
	return string(result)
}
