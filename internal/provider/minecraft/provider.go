package minecraft

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
	"github.com/tassis/rootlet/internal/rcon"
	"github.com/tassis/rootlet/internal/server"
)

const DriverID = "minecraft-java"
const versionCatalogTTL = 15 * time.Minute

var ErrEULANotAccepted = errors.New("Minecraft EULA is not accepted")

type Provider struct {
	root             string
	settingsMu       sync.Mutex
	mu               sync.Mutex
	acquirer         *managed.Acquirer
	versionCatalog   VersionCatalog
	versionCatalogAt time.Time
	client           *rcon.Client
}

func New(root string, acquirer *managed.Acquirer) *Provider {
	return &Provider{root: root, acquirer: acquirer, client: &rcon.Client{Timeout: 2 * time.Second, IdleTimeout: 100 * time.Millisecond}}
}

func (p *Provider) SetManagedAcquirer(acquirer *managed.Acquirer) {
	if acquirer == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.acquirer = acquirer
	p.versionCatalog = VersionCatalog{}
	p.versionCatalogAt = time.Time{}
}

func (p *Provider) MinecraftVersions(ctx context.Context) (VersionCatalog, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	copyCatalog := func(value VersionCatalog) VersionCatalog {
		value.Versions = append([]string{}, value.Versions...)
		return value
	}
	if p.versionCatalog.LatestRelease != "" && time.Since(p.versionCatalogAt) < versionCatalogTTL {
		return copyCatalog(p.versionCatalog), nil
	}
	if p.acquirer == nil || p.acquirer.HTTP == nil {
		return VersionCatalog{}, errors.New("managed provider HTTP transport is not configured")
	}
	catalog, err := (managed.Mojang{HTTP: p.acquirer.HTTP}).ReleaseCatalog(ctx)
	if err != nil {
		if p.versionCatalog.LatestRelease != "" {
			stale := copyCatalog(p.versionCatalog)
			stale.Stale = true
			return stale, nil
		}
		return VersionCatalog{}, err
	}
	p.versionCatalog = VersionCatalog{LatestRelease: catalog.LatestRelease, Versions: append([]string{}, catalog.Versions...)}
	p.versionCatalogAt = time.Now()
	return copyCatalog(p.versionCatalog), nil
}

func (p *Provider) CheckStart() error {
	if !eulaAccepted(filepath.Join(p.root, "eula.txt")) {
		return ClassifyError(ErrEULANotAccepted)
	}
	return nil
}

func (p *Provider) AcceptEULA() error {
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	path := filepath.Join(p.root, "eula.txt")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = nil
	} else if err != nil {
		return fmt.Errorf("read eula.txt: %w", err)
	}
	updated := updateOrderedProperties(string(data), map[string]string{"eula": "true"}, []string{"eula"})
	if err := writeFileAtomically(path, []byte(updated)); err != nil {
		return fmt.Errorf("accept Minecraft EULA: %w", err)
	}
	return nil
}

func (p *Provider) Inspect() provider.Inspection {
	eulaState, eulaDetail := "blocked", "Accept the Minecraft EULA before starting the server."
	if eulaAccepted(filepath.Join(p.root, "eula.txt")) {
		eulaState, eulaDetail = "ready", "Minecraft EULA accepted."
	}
	result := provider.Inspection{Requirements: []server.ReadinessCheck{{ID: "eula", State: eulaState, Label: "Minecraft EULA", Detail: eulaDetail, Action: "eula"}}}
	properties, exists := readProperties(filepath.Join(p.root, "server.properties"))
	state, detail := "missing", "server.properties will appear after the server generates it."
	if exists {
		state, detail = "ready", "server.properties is available."
	}
	result.Readiness = append(result.Readiness, server.ReadinessCheck{ID: "server-properties", State: state, Label: "Server configuration", Detail: detail, Action: "server"})
	state, detail = "inactive", "RCON is optional and currently disabled."
	if strings.EqualFold(properties["enable-rcon"], "true") {
		state = "ready"
		port := 25575
		if value := properties["rcon.port"]; value != "" {
			parsed, err := strconv.Atoi(value)
			if err != nil || parsed < 1 || parsed > 65535 {
				state, detail = "blocked", "rcon.port must be a number from 1 to 65535."
			} else {
				port = parsed
			}
		}
		if strings.TrimSpace(properties["rcon.password"]) == "" {
			state, detail = "blocked", "Set rcon.password before enabling RCON."
		} else if state == "ready" {
			detail = fmt.Sprintf("RCON is configured on port %d.", port)
		}
	}
	result.Readiness = append(result.Readiness, server.ReadinessCheck{ID: "rcon", State: state, Label: "RCON", Detail: detail, Action: "rcon", Optional: true})
	result.Facts = []server.InstanceFact{{Key: "PORT", Value: strconv.Itoa(intProperty(properties, "server-port", 25565))}}
	result.MaxPlayers = intProperty(properties, "max-players", 20)
	return result
}

func (p *Provider) Services() provider.Services {
	return provider.Services{Kind: DriverID, Label: "Minecraft Java", Launch: p, Preparer: p, Console: p, Settings: p, Actions: p, DefinitionView: p, PreparationError: PreparationError, ClassifyError: ClassifyError}
}

func (p *Provider) Identity(definition server.Definition) provider.IdentityView {
	config, err := ReadConfig(definition)
	if err != nil {
		return provider.IdentityView{}
	}
	return provider.IdentityView{Platform: config.Platform, Version: config.Version}
}

func readProperties(path string) (map[string]string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}, false
	}
	properties := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			properties[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return properties, true
}

func intProperty(properties map[string]string, key string, fallback int) int {
	value, err := strconv.Atoi(properties[key])
	if err != nil {
		return fallback
	}
	return value
}

func eulaAccepted(path string) bool {
	properties, exists := readProperties(path)
	return exists && strings.EqualFold(properties["eula"], "true")
}
