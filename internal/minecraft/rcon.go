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

	rootletrcon "github.com/tassis/rootlet/internal/rcon"
)

const rconRefreshInterval = 1500 * time.Millisecond

var listPattern = regexp.MustCompile(`(?i)(\d+)\s+of\s+a\s+max\s+of\s+(\d+)\s+players?\s+online\s*:?\s*(.*)$`)

type rconConnectionSettings struct {
	enabled  bool
	address  string
	password string
}

func (m *Manager) Refresh(ctx context.Context) {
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
		m.mu.Lock()
		m.rcon = RCONStatus{}
		m.players = []string{}
		if m.cmd != nil && m.status == "starting" {
			m.status = "online"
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
	}
	if parseErr == nil {
		m.players = players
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
	} else if m.status != "stopping" {
		m.status = "starting"
	}
}

func (m *Manager) rconSettings() rconConnectionSettings {
	properties, _ := readProperties(filepath.Join(m.root, "server.properties"))
	m.mu.Lock()
	config := m.config
	m.mu.Unlock()

	enabled := strings.EqualFold(properties["enable-rcon"], "true")
	password := properties["rcon.password"]
	if config.RCONPassword != "" {
		password = config.RCONPassword
		enabled = true
	}
	address := config.RCONAddress
	if address != "" {
		enabled = true
	}
	if address == "" {
		address = net.JoinHostPort("127.0.0.1", strconv.Itoa(intProperty(properties, "rcon.port", 25575)))
	}
	return rconConnectionSettings{enabled: enabled, address: address, password: password}
}

func (m *Manager) executeRCON(ctx context.Context, settings rconConnectionSettings, command string) (string, error) {
	client := rootletrcon.Client{Timeout: 2 * time.Second, IdleTimeout: 100 * time.Millisecond}
	return client.Execute(ctx, settings.address, settings.password, command)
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
