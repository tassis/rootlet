package minecraft

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrServerPropertiesNotFound = errors.New("server.properties does not exist; start the server once to generate it")
var ErrServerSettingsConflict = errors.New("server.properties changed since it was loaded; reload before saving")

type ServerSettingsValidationError struct {
	Message string
}

func (e *ServerSettingsValidationError) Error() string {
	return e.Message
}

type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type ServerSettingField struct {
	Key         string          `json:"key"`
	Group       string          `json:"group"`
	Label       string          `json:"label"`
	Type        string          `json:"type"`
	Default     string          `json:"default"`
	Description string          `json:"description"`
	Options     []SettingOption `json:"options,omitempty"`
	Min         *int            `json:"min,omitempty"`
	Max         *int            `json:"max,omitempty"`
}

// ServerSettings is the intentional operator-facing server.properties editor,
// including its raw document and password field. It is never a local-state view.
type ServerSettings struct {
	Exists      bool                 `json:"exists"`
	Properties  map[string]string    `json:"properties"`
	Fields      []ServerSettingField `json:"fields"`
	Raw         string               `json:"raw"`
	Revision    string               `json:"revision"`
	UnknownKeys []string             `json:"unknownKeys"`
	ModifiedAt  string               `json:"modifiedAt,omitempty"`
}

var serverSettingFields = []ServerSettingField{
	{Key: "motd", Group: "general", Label: "Server description", Type: "text", Default: "A Minecraft Server", Description: "Shown below the server name in the multiplayer server list."},
	{Key: "max-players", Group: "general", Label: "Maximum players", Type: "number", Default: "20", Description: "Maximum number of players allowed online at once.", Min: intPointer(1), Max: intPointer(1000)},
	{Key: "online-mode", Group: "general", Label: "Online mode", Type: "boolean", Default: "true", Description: "Verify players against Mojang services. Disabling this weakens identity security."},
	{Key: "enable-status", Group: "general", Label: "Server status", Type: "boolean", Default: "true", Description: "Allow the server to appear online in the multiplayer server list."},
	{Key: "hide-online-players", Group: "general", Label: "Hide online players", Type: "boolean", Default: "false", Description: "Do not include the player sample in status responses."},
	{Key: "player-idle-timeout", Group: "general", Label: "Idle timeout", Type: "number", Default: "0", Description: "Minutes before an idle player is kicked. Zero disables the timeout.", Min: intPointer(0), Max: intPointer(2147483647)},
	{Key: "difficulty", Group: "gameplay", Label: "Difficulty", Type: "select", Default: "easy", Description: "Default world difficulty.", Options: []SettingOption{{Value: "peaceful", Label: "Peaceful"}, {Value: "easy", Label: "Easy"}, {Value: "normal", Label: "Normal"}, {Value: "hard", Label: "Hard"}}},
	{Key: "gamemode", Group: "gameplay", Label: "Default game mode", Type: "select", Default: "survival", Description: "Game mode assigned to new players.", Options: []SettingOption{{Value: "survival", Label: "Survival"}, {Value: "creative", Label: "Creative"}, {Value: "adventure", Label: "Adventure"}, {Value: "spectator", Label: "Spectator"}}},
	{Key: "pvp", Group: "gameplay", Label: "Player versus player", Type: "boolean", Default: "true", Description: "Allow players to directly damage one another."},
	{Key: "allow-flight", Group: "gameplay", Label: "Allow flight", Type: "boolean", Default: "false", Description: "Allow survival players to remain airborne when a mod or plugin enables flight."},
	{Key: "allow-nether", Group: "gameplay", Label: "Allow Nether", Type: "boolean", Default: "true", Description: "Enable travel through Nether portals."},
	{Key: "server-port", Group: "network", Label: "Server port", Type: "number", Default: "25565", Description: "TCP port used by Minecraft clients.", Min: intPointer(1), Max: intPointer(65535)},
	{Key: "server-ip", Group: "network", Label: "Bind address", Type: "text", Default: "", Description: "Local IP to bind. Leave blank to listen on all available interfaces."},
	{Key: "enable-rcon", Group: "network", Label: "RCON remote console", Type: "boolean", Default: "false", Description: "Allow Rootlet to send commands and read the live player list over RCON."},
	{Key: "rcon.port", Group: "network", Label: "RCON port", Type: "number", Default: "25575", Description: "TCP port used by the RCON console. Keep it protected by the host firewall.", Min: intPointer(1), Max: intPointer(65535)},
	{Key: "rcon.password", Group: "network", Label: "RCON password", Type: "password", Default: "", Description: "Secret Rootlet uses to authenticate. Required when RCON is enabled."},
	{Key: "view-distance", Group: "performance", Label: "View distance", Type: "number", Default: "10", Description: "Chunk radius sent to each player. Lower values reduce server load.", Min: intPointer(3), Max: intPointer(32)},
	{Key: "simulation-distance", Group: "performance", Label: "Simulation distance", Type: "number", Default: "10", Description: "Chunk radius in which entities and game ticks remain active.", Min: intPointer(3), Max: intPointer(32)},
}

func intPointer(value int) *int {
	return &value
}

func (m *Provider) ServerSettings() (ServerSettings, error) {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	return m.serverSettingsLocked()
}

func (m *Provider) serverSettingsLocked() (ServerSettings, error) {
	path := filepath.Join(m.root, "server.properties")
	result := ServerSettings{
		Properties:  make(map[string]string, len(serverSettingFields)),
		Fields:      append([]ServerSettingField(nil), serverSettingFields...),
		UnknownKeys: []string{},
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = nil
	} else if err != nil {
		return ServerSettings{}, fmt.Errorf("read server.properties: %w", err)
	}
	if !utf8.Valid(data) {
		return ServerSettings{}, errors.New("server.properties is not valid UTF-8 text")
	}
	result.Exists = data != nil
	result.Raw = string(data)
	result.Revision = documentRevision(data)
	properties := parsePropertyDocument(result.Raw)
	known := make(map[string]struct{}, len(serverSettingFields))
	for _, field := range serverSettingFields {
		known[field.Key] = struct{}{}
		result.Properties[field.Key] = field.Default
		if value, ok := properties[field.Key]; ok {
			result.Properties[field.Key] = normalizeEditorValue(field, value)
		}
	}
	for key := range properties {
		if _, ok := known[key]; !ok {
			result.UnknownKeys = append(result.UnknownKeys, key)
		}
	}
	sort.Strings(result.UnknownKeys)
	if result.Exists {
		if info, err := os.Stat(path); err == nil {
			result.ModifiedAt = info.ModTime().UTC().Format(time.RFC3339)
		}
	}
	return result, nil
}

func (m *Provider) ReplaceServerProperties(raw, revision string) (ServerSettings, error) {
	if len(raw) > 1024*1024 {
		return ServerSettings{}, validationError("server.properties must be smaller than 1 MiB")
	}
	if strings.ContainsRune(raw, '\x00') {
		return ServerSettings{}, validationError("server.properties cannot contain null bytes")
	}
	if !utf8.ValidString(raw) {
		return ServerSettings{}, validationError("server.properties must be valid UTF-8 text")
	}
	if err := validateRCONProperties(parsePropertyDocument(raw)); err != nil {
		return ServerSettings{}, err
	}
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	path := filepath.Join(m.root, "server.properties")
	if _, err := readSettingsRevision(path, revision); err != nil {
		return ServerSettings{}, err
	}
	if err := writeFileAtomically(path, []byte(raw)); err != nil {
		return ServerSettings{}, err
	}
	return m.serverSettingsLocked()
}

func (m *Provider) UpdateServerSettings(updates map[string]string, revision string) (ServerSettings, error) {
	if len(updates) == 0 {
		return ServerSettings{}, validationError("at least one server property is required")
	}
	fields := make(map[string]ServerSettingField, len(serverSettingFields))
	for _, field := range serverSettingFields {
		fields[field.Key] = field
	}
	validated := make(map[string]string, len(updates))
	for key, value := range updates {
		field, ok := fields[key]
		if !ok {
			return ServerSettings{}, validationError("unsupported server property %q", key)
		}
		value, err := validateSetting(field, value)
		if err != nil {
			return ServerSettings{}, validationError("%s", err)
		}
		validated[key] = value
	}

	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	path := filepath.Join(m.root, "server.properties")
	data, err := readSettingsRevision(path, revision)
	if err != nil {
		return ServerSettings{}, err
	}
	effective := parsePropertyDocument(string(data))
	for key, value := range validated {
		effective[key] = value
	}
	if err := validateRCONProperties(effective); err != nil {
		return ServerSettings{}, err
	}
	updated := updatePropertyDocument(string(data), validated)
	if err := writeFileAtomically(path, []byte(updated)); err != nil {
		return ServerSettings{}, err
	}
	return m.serverSettingsLocked()
}

func validateRCONProperties(properties map[string]string) error {
	if strings.EqualFold(properties["enable-rcon"], "true") && strings.TrimSpace(properties["rcon.password"]) == "" {
		return validationError("RCON password is required when RCON is enabled")
	}
	return nil
}

func readSettingsRevision(path, revision string) ([]byte, error) {
	if revision == "" {
		return nil, validationError("settings revision is required")
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if documentRevision(nil) != revision {
			return nil, ErrServerSettingsConflict
		}
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read server.properties: %w", err)
	}
	if documentRevision(data) != revision {
		return nil, ErrServerSettingsConflict
	}
	return data, nil
}

func documentRevision(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func parsePropertyDocument(document string) map[string]string {
	properties := make(map[string]string)
	for _, line := range strings.Split(document, "\n") {
		key, ok := propertyLineKey(line)
		if !ok {
			continue
		}
		_, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		properties[key] = strings.TrimSpace(value)
	}
	return properties
}

func normalizeEditorValue(field ServerSettingField, value string) string {
	if field.Type == "boolean" && (strings.EqualFold(value, "true") || strings.EqualFold(value, "false")) {
		return strings.ToLower(value)
	}
	legacy := map[string]map[string]string{
		"difficulty": {"0": "peaceful", "1": "easy", "2": "normal", "3": "hard"},
		"gamemode":   {"0": "survival", "1": "creative", "2": "adventure", "3": "spectator"},
	}
	if normalized, ok := legacy[field.Key][value]; ok {
		return normalized
	}
	return value
}

func validationError(format string, values ...any) error {
	return &ServerSettingsValidationError{Message: fmt.Sprintf(format, values...)}
}

func validateSetting(field ServerSettingField, value string) (string, error) {
	if strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("%s must be a single line", field.Label)
	}
	value = strings.TrimSpace(value)
	switch field.Type {
	case "boolean":
		value = strings.ToLower(value)
		if value != "true" && value != "false" {
			return "", fmt.Errorf("%s must be true or false", field.Label)
		}
	case "number":
		number, err := strconv.Atoi(value)
		if err != nil {
			return "", fmt.Errorf("%s must be a whole number", field.Label)
		}
		if field.Min != nil && number < *field.Min {
			return "", fmt.Errorf("%s must be at least %d", field.Label, *field.Min)
		}
		if field.Max != nil && number > *field.Max {
			return "", fmt.Errorf("%s must be at most %d", field.Label, *field.Max)
		}
	case "select":
		for _, option := range field.Options {
			if value == option.Value {
				return value, nil
			}
		}
		return "", fmt.Errorf("%s has an unsupported value", field.Label)
	case "text", "password":
		if len(value) > 1024 {
			return "", fmt.Errorf("%s is too long", field.Label)
		}
	}
	if field.Key == "server-ip" {
		if err := validateBindAddress(value); err != nil {
			return "", err
		}
	}
	return value, nil
}

func validateBindAddress(value string) error {
	if value == "" {
		return nil
	}
	ip := net.ParseIP(value)
	if ip == nil {
		return errors.New("Bind address must be an IP address or left blank")
	}
	if ip.IsLoopback() || ip.IsUnspecified() {
		return nil
	}
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return fmt.Errorf("inspect local network addresses: %w", err)
	}
	for _, address := range addresses {
		local, _, err := net.ParseCIDR(address.String())
		if err == nil && local.Equal(ip) {
			return nil
		}
	}
	return fmt.Errorf("Bind address %s is not assigned to this machine", value)
}

func updatePropertyDocument(document string, updates map[string]string) string {
	orderedKeys := make([]string, 0, len(serverSettingFields))
	for _, field := range serverSettingFields {
		orderedKeys = append(orderedKeys, field.Key)
	}
	return updateOrderedProperties(document, updates, orderedKeys)
}

func updateOrderedProperties(document string, updates map[string]string, orderedKeys []string) string {
	lines := strings.SplitAfter(document, "\n")
	lineEnding := "\n"
	if strings.Contains(document, "\r\n") {
		lineEnding = "\r\n"
	}
	last := make(map[string]int, len(updates))
	for index, line := range lines {
		if key, ok := propertyLineKey(line); ok {
			if _, updating := updates[key]; updating {
				last[key] = index
			}
		}
	}
	for _, key := range orderedKeys {
		value, updating := updates[key]
		if !updating {
			continue
		}
		if index, ok := last[key]; ok {
			ending := ""
			if strings.HasSuffix(lines[index], "\r\n") {
				ending = "\r\n"
			} else if strings.HasSuffix(lines[index], "\n") {
				ending = "\n"
			}
			lines[index] = key + "=" + value + ending
			continue
		}
		if len(lines) > 0 && lines[len(lines)-1] != "" && !strings.HasSuffix(lines[len(lines)-1], "\n") {
			lines[len(lines)-1] += lineEnding
		}
		lines = append(lines, key+"="+value+lineEnding)
	}
	return strings.Join(lines, "")
}

func propertyLineKey(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	key, _, ok := strings.Cut(trimmed, "=")
	if !ok {
		return "", false
	}
	return strings.TrimSpace(key), true
}

func writeFileAtomically(path string, data []byte) error {
	name := filepath.Base(path)
	info, err := os.Lstat(path)
	mode := os.FileMode(0o600)
	if errors.Is(err, os.ErrNotExist) {
		info = nil
	} else if err != nil {
		return fmt.Errorf("inspect %s: %w", name, err)
	}
	if info != nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to replace a symlinked %s", name)
	}
	if info != nil {
		mode = info.Mode().Perm()
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), "."+name+"-*")
	if err != nil {
		return fmt.Errorf("create temporary %s: %w", name, err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(mode); err != nil {
		temporary.Close()
		return fmt.Errorf("set %s permissions: %w", name, err)
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("sync %s: %w", name, err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace %s: %w", name, err)
	}
	if directory, err := os.Open(filepath.Dir(path)); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}
