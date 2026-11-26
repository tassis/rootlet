package minecraft

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tassis/rootlet/internal/provider"
)

var listPattern = regexp.MustCompile(`(?i)(\d+)\s+of\s+a\s+max\s+of\s+(\d+)\s+players?\s+online\s*:?\s*(.*)$`)

func (p *Provider) Settings() provider.ConsoleSettings {
	properties, _ := readProperties(filepath.Join(p.root, "server.properties"))
	return provider.ConsoleSettings{Enabled: strings.EqualFold(properties["enable-rcon"], "true"), Password: properties["rcon.password"], Address: net.JoinHostPort("127.0.0.1", strconv.Itoa(intProperty(properties, "rcon.port", 25575)))}
}

func (p *Provider) Execute(ctx context.Context, settings provider.ConsoleSettings, command string) (string, error) {
	return p.client.Execute(ctx, settings.Address, settings.Password, command)
}

func (p *Provider) Close() error { return p.client.Close() }

func (p *Provider) Query(ctx context.Context, settings provider.ConsoleSettings) (provider.ConsoleObservation, error) {
	response, err := p.Execute(ctx, settings, "list")
	if err != nil {
		return provider.ConsoleObservation{}, err
	}
	players, count, maximum, parseErr := p.ParsePlayers(response)
	observation := provider.ConsoleObservation{Players: players, PlayerCount: count, MaxPlayers: maximum}
	if parseErr != nil {
		observation.Warning = parseErr.Error()
	}
	return observation, nil
}

func (p *Provider) RequestStop(ctx context.Context, settings provider.ConsoleSettings) error {
	if !settings.Enabled || settings.Password == "" {
		return fmt.Errorf("remote stop is unavailable")
	}
	_, err := p.Execute(ctx, settings, "stop")
	return err
}

func (p *Provider) ObserveReply(command, response string) (provider.ConsoleObservation, bool) {
	if !strings.EqualFold(command, "list") {
		return provider.ConsoleObservation{}, false
	}
	players, count, maximum, err := p.ParsePlayers(response)
	if err != nil {
		return provider.ConsoleObservation{}, false
	}
	return provider.ConsoleObservation{Players: players, PlayerCount: count, MaxPlayers: maximum}, true
}

func (p *Provider) ParsePlayers(response string) ([]string, int, int, error) {
	runes := []rune(strings.TrimSpace(response))
	cleanedRunes := make([]rune, 0, len(runes))
	for index := 0; index < len(runes); index++ {
		if runes[index] == '§' && index+1 < len(runes) {
			index++
			continue
		}
		cleanedRunes = append(cleanedRunes, runes[index])
	}
	cleaned := string(cleanedRunes)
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
