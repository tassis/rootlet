package minecraft

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxLogLines = 500

type Config struct {
	Jar                string   `json:"jar"`
	Java               string   `json:"java"`
	InitialMemory      string   `json:"initialMemory"`
	MaxMemory          string   `json:"maxMemory"`
	ExtraArgs          []string `json:"extraArgs,omitempty"`
	RCONAddress        string   `json:"rconAddress,omitempty"`
	RCONPassword       string   `json:"rconPassword,omitempty"`
	StopTimeoutSeconds int      `json:"stopTimeoutSeconds,omitempty"`
}

type RCONStatus struct {
	Enabled     bool   `json:"enabled"`
	Connected   bool   `json:"connected"`
	Address     string `json:"address,omitempty"`
	LastError   string `json:"lastError,omitempty"`
	LastCheck   string `json:"lastCheck,omitempty"`
	PlayerCount int    `json:"playerCount"`
	MaxPlayers  int    `json:"maxPlayers"`
}

type Snapshot struct {
	Name             string     `json:"name"`
	Root             string     `json:"root"`
	Status           string     `json:"status"`
	PID              int        `json:"pid,omitempty"`
	StartedAt        string     `json:"startedAt,omitempty"`
	Jar              string     `json:"jar,omitempty"`
	JarCandidates    []string   `json:"jarCandidates"`
	Java             string     `json:"java"`
	InitialMemory    string     `json:"initialMemory"`
	MaxMemory        string     `json:"maxMemory"`
	PropertiesExists bool       `json:"propertiesExists"`
	EULAAccepted     bool       `json:"eulaAccepted"`
	MOTD             string     `json:"motd,omitempty"`
	Port             int        `json:"port"`
	MaxPlayers       int        `json:"maxPlayers"`
	Players          []string   `json:"players"`
	Logs             []string   `json:"logs"`
	RCON             RCONStatus `json:"rcon"`
}

type OverviewSnapshot struct {
	Name             string   `json:"name"`
	Root             string   `json:"root"`
	Jar              string   `json:"jar,omitempty"`
	JarCandidates    []string `json:"jarCandidates"`
	Java             string   `json:"java"`
	InitialMemory    string   `json:"initialMemory"`
	MaxMemory        string   `json:"maxMemory"`
	PropertiesExists bool     `json:"propertiesExists"`
	EULAAccepted     bool     `json:"eulaAccepted"`
	MOTD             string   `json:"motd,omitempty"`
	Port             int      `json:"port"`
	MaxPlayers       int      `json:"maxPlayers"`
}

type RuntimeSnapshot struct {
	Status     string     `json:"status"`
	PID        int        `json:"pid,omitempty"`
	StartedAt  string     `json:"startedAt,omitempty"`
	MaxPlayers int        `json:"maxPlayers"`
	Players    []string   `json:"players"`
	RCON       RCONStatus `json:"rcon"`
}

type LogBatch struct {
	Cursor uint64   `json:"cursor"`
	Lines  []string `json:"lines"`
	Reset  bool     `json:"reset"`
}

type Manager struct {
	root          string
	config        Config
	mu            sync.Mutex
	settingsMu    sync.Mutex
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	startedAt     time.Time
	logs          *logBuffer
	status        string
	players       []string
	rcon          RCONStatus
	lastRCONCheck time.Time
}

func NewManager(root string) (*Manager, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve root: %w", err)
	}

	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("read root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("root is not a directory: %s", absRoot)
	}

	config := Config{
		InitialMemory:      "1G",
		MaxMemory:          "2G",
		StopTimeoutSeconds: 30,
	}
	if err := loadConfig(absRoot, &config); err != nil {
		return nil, err
	}

	candidates := discoverJars(absRoot)
	if config.Jar == "" && len(candidates) > 0 {
		config.Jar = candidates[0]
	}
	if config.Java == "" {
		config.Java = resolveJava(absRoot)
	}

	return &Manager{
		root:    absRoot,
		config:  config,
		logs:    newLogBuffer(),
		status:  "offline",
		players: []string{},
	}, nil
}

func (m *Manager) Root() string {
	return m.root
}

func (m *Manager) Snapshot() Snapshot {
	overview := m.Overview()
	runtime := m.Runtime()
	return Snapshot{
		Name:             overview.Name,
		Root:             overview.Root,
		Status:           runtime.Status,
		PID:              runtime.PID,
		StartedAt:        runtime.StartedAt,
		Jar:              overview.Jar,
		JarCandidates:    overview.JarCandidates,
		Java:             overview.Java,
		InitialMemory:    overview.InitialMemory,
		MaxMemory:        overview.MaxMemory,
		PropertiesExists: overview.PropertiesExists,
		EULAAccepted:     overview.EULAAccepted,
		MOTD:             overview.MOTD,
		Port:             overview.Port,
		MaxPlayers:       runtime.MaxPlayers,
		Players:          runtime.Players,
		Logs:             m.logs.Lines(),
		RCON:             runtime.RCON,
	}
}

func (m *Manager) Overview() OverviewSnapshot {
	m.mu.Lock()
	config := m.config
	m.mu.Unlock()

	properties, propertiesExists := readProperties(filepath.Join(m.root, "server.properties"))
	port := intProperty(properties, "server-port", 25565)
	maxPlayers := intProperty(properties, "max-players", 20)
	name := filepath.Base(m.root)
	if name == "." || name == string(filepath.Separator) {
		name = "Minecraft Server"
	}

	return OverviewSnapshot{
		Name:             name,
		Root:             m.root,
		Jar:              config.Jar,
		JarCandidates:    discoverJars(m.root),
		Java:             config.Java,
		InitialMemory:    config.InitialMemory,
		MaxMemory:        config.MaxMemory,
		PropertiesExists: propertiesExists,
		EULAAccepted:     eulaAccepted(filepath.Join(m.root, "eula.txt")),
		MOTD:             properties["motd"],
		Port:             port,
		MaxPlayers:       maxPlayers,
	}
}

func (m *Manager) Runtime() RuntimeSnapshot {
	m.mu.Lock()
	runtime := RuntimeSnapshot{
		Status:     m.status,
		Players:    append([]string{}, m.players...),
		RCON:       m.rcon,
		MaxPlayers: m.rcon.MaxPlayers,
	}
	if m.cmd != nil && m.cmd.Process != nil {
		runtime.PID = m.cmd.Process.Pid
		runtime.StartedAt = m.startedAt.UTC().Format(time.RFC3339)
	}
	m.mu.Unlock()
	if runtime.MaxPlayers <= 0 {
		properties, _ := readProperties(filepath.Join(m.root, "server.properties"))
		runtime.MaxPlayers = intProperty(properties, "max-players", 20)
	}
	return runtime
}

func (m *Manager) Logs(after uint64) LogBatch {
	return m.logs.After(after)
}

func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.cmd != nil || m.status != "offline" || m.rcon.Connected {
		return errors.New("server is already running")
	}
	if m.config.Jar == "" {
		return errors.New("no server JAR found in the managed root")
	}

	jar := filepath.Clean(m.config.Jar)
	if filepath.IsAbs(jar) || jar == ".." || strings.HasPrefix(jar, ".."+string(filepath.Separator)) {
		return errors.New("configured JAR must be inside the managed root")
	}
	jarPath := filepath.Join(m.root, jar)
	if info, err := os.Stat(jarPath); err != nil || info.IsDir() {
		return fmt.Errorf("server JAR is unavailable: %s", jar)
	}
	if !javaAvailable(m.config.Java) {
		return fmt.Errorf("java runtime is unavailable: %s", m.config.Java)
	}

	args := []string{"-Xms" + m.config.InitialMemory, "-Xmx" + m.config.MaxMemory}
	args = append(args, m.config.ExtraArgs...)
	args = append(args, "-jar", jar, "nogui")

	cmd := exec.Command(m.config.Java, args...)
	cmd.Dir = m.root
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open server input: %w", err)
	}
	cmd.Stdout = m.logs
	cmd.Stderr = m.logs

	if err := cmd.Start(); err != nil {
		stdin.Close()
		m.status = "offline"
		return fmt.Errorf("start server: %w", err)
	}

	m.cmd = cmd
	m.stdin = stdin
	m.startedAt = time.Now()
	m.status = "starting"
	m.logs.Append(fmt.Sprintf("[Rootlet] Started %s with PID %d", jar, cmd.Process.Pid))
	go m.wait(cmd)
	return nil
}

func (m *Manager) Stop(ctx context.Context) error {
	m.mu.Lock()
	if m.status == "offline" && !m.rcon.Connected {
		m.mu.Unlock()
		return errors.New("server is not running")
	}
	previousStatus := m.status
	m.status = "stopping"
	cmd := m.cmd
	stdin := m.stdin
	timeout := time.Duration(m.config.StopTimeoutSeconds) * time.Second
	m.mu.Unlock()

	settings := m.rconSettings()
	if settings.enabled && settings.password != "" {
		_, err := m.executeRCON(ctx, settings, "stop")
		if err == nil {
			m.logs.Append("[Rootlet] Stop requested through RCON")
			if cmd != nil {
				go m.killAfter(cmd, timeout)
			}
			return nil
		}
		m.logs.Append("[Rootlet] RCON stop failed, falling back to stdin: " + err.Error())
	}
	if stdin != nil {
		if _, err := io.WriteString(stdin, "stop\n"); err == nil {
			m.logs.Append("[Rootlet] Stop requested through stdin")
			if cmd != nil {
				go m.killAfter(cmd, timeout)
			}
			return nil
		}
	}

	m.mu.Lock()
	if m.status == "stopping" {
		m.status = previousStatus
	}
	m.mu.Unlock()
	return errors.New("unable to deliver the stop command")
}

func (m *Manager) SendCommand(ctx context.Context, command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return errors.New("command cannot be empty")
	}
	if strings.ContainsAny(command, "\r\n") {
		return errors.New("command must be a single line")
	}

	m.mu.Lock()
	status := m.status
	stdin := m.stdin
	m.mu.Unlock()
	if status == "offline" || status == "stopping" {
		return errors.New("server is not accepting commands")
	}

	settings := m.rconSettings()
	if settings.enabled && settings.password != "" {
		response, err := m.executeRCON(ctx, settings, command)
		if err == nil {
			m.logs.Append("> " + command)
			if response != "" {
				m.logs.Append(response)
			}
			if strings.EqualFold(command, "list") {
				m.updatePlayerList(response)
			}
			return nil
		}
		if stdin == nil {
			return fmt.Errorf("send command through rcon: %w", err)
		}
		m.logs.Append("[Rootlet] RCON command failed, falling back to stdin: " + err.Error())
	}
	if stdin == nil {
		return errors.New("server console is unavailable")
	}
	if _, err := io.WriteString(stdin, command+"\n"); err != nil {
		return fmt.Errorf("send command: %w", err)
	}
	m.logs.Append("> " + command)
	return nil
}

func (m *Manager) wait(cmd *exec.Cmd) {
	err := cmd.Wait()

	m.mu.Lock()
	if m.cmd == cmd {
		m.cmd = nil
		m.stdin = nil
		m.startedAt = time.Time{}
		m.status = "offline"
		m.players = []string{}
		m.rcon.Connected = false
		m.rcon.PlayerCount = 0
	}
	m.mu.Unlock()

	if err != nil {
		m.logs.Append("[Rootlet] Server exited: " + err.Error())
		return
	}
	m.logs.Append("[Rootlet] Server stopped")
}

func loadConfig(root string, config *Config) error {
	data, err := os.ReadFile(filepath.Join(root, ".rootlet", "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	if err := json.Unmarshal(data, config); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	if config.Java == "" {
		config.Java = resolveJava(root)
	}
	if config.InitialMemory == "" {
		config.InitialMemory = "1G"
	}
	if config.MaxMemory == "" {
		config.MaxMemory = "2G"
	}
	if config.StopTimeoutSeconds <= 0 {
		config.StopTimeoutSeconds = 30
	}
	return nil
}

func resolveJava(root string) string {
	executable := "java"
	if runtime.GOOS == "windows" {
		executable = "java.exe"
	}
	for _, candidate := range []string{
		filepath.Join(root, ".rootlet", "runtime", "java", "bin", executable),
		filepath.Join(root, "runtime", "java", "bin", executable),
	} {
		if javaAvailable(candidate) {
			return candidate
		}
	}
	if candidate, err := exec.LookPath(executable); err == nil {
		return candidate
	}
	return executable
}

func javaAvailable(java string) bool {
	if filepath.IsAbs(java) || strings.ContainsRune(java, filepath.Separator) {
		info, err := os.Stat(java)
		if err != nil || info.IsDir() {
			return false
		}
		return runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0
	}
	_, err := exec.LookPath(java)
	return err == nil
}

func (m *Manager) killAfter(cmd *exec.Cmd, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	<-timer.C

	m.mu.Lock()
	stillRunning := m.cmd == cmd && m.status == "stopping"
	m.mu.Unlock()
	if stillRunning && cmd.Process != nil {
		m.logs.Append("[Rootlet] Graceful stop timed out; terminating the server process")
		_ = cmd.Process.Kill()
	}
}

func discoverJars(root string) []string {
	matches, err := filepath.Glob(filepath.Join(root, "*.jar"))
	if err != nil {
		return []string{}
	}

	result := make([]string, 0, len(matches))
	for _, match := range matches {
		name := filepath.Base(match)
		lower := strings.ToLower(name)
		if strings.Contains(lower, "installer") || strings.Contains(lower, "sources") {
			continue
		}
		result = append(result, name)
	}

	sort.SliceStable(result, func(i, j int) bool {
		return jarPriority(result[i]) < jarPriority(result[j])
	})
	return result
}

func jarPriority(name string) string {
	lower := strings.ToLower(name)
	switch lower {
	case "server.jar":
		return "0" + lower
	case "fabric-server-launch.jar":
		return "1" + lower
	default:
		return "2" + lower
	}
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
		key, value, ok := strings.Cut(line, "=")
		if ok {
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

type logBuffer struct {
	mu      sync.Mutex
	lines   []string
	partial string
	cursor  uint64
}

func newLogBuffer() *logBuffer {
	return &logBuffer{lines: make([]string, 0, maxLogLines)}
}

func (b *logBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	text := b.partial + strings.ReplaceAll(string(data), "\r\n", "\n")
	parts := strings.Split(text, "\n")
	b.partial = parts[len(parts)-1]
	for _, line := range parts[:len(parts)-1] {
		b.appendLocked(line)
	}
	return len(data), nil
}

func (b *logBuffer) Append(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.appendLocked(line)
}

func (b *logBuffer) appendLocked(line string) {
	b.lines = append(b.lines, line)
	b.cursor++
	if len(b.lines) > maxLogLines {
		b.lines = append([]string(nil), b.lines[len(b.lines)-maxLogLines:]...)
	}
}

func (b *logBuffer) After(after uint64) LogBatch {
	b.mu.Lock()
	defer b.mu.Unlock()
	start := b.cursor - uint64(len(b.lines))
	reset := after < start || after > b.cursor
	if reset {
		after = start
	}
	lines := append([]string{}, b.lines[int(after-start):]...)
	return LogBatch{Cursor: b.cursor, Lines: lines, Reset: reset}
}

func (b *logBuffer) Lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	lines := make([]string, len(b.lines))
	copy(lines, b.lines)
	if b.partial != "" {
		lines = append(lines, b.partial)
	}
	return lines
}
