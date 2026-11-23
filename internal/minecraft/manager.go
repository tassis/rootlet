package minecraft

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	runtimejava "github.com/tassis/rootlet/internal/java"
	rootletrcon "github.com/tassis/rootlet/internal/rcon"
	rootsettings "github.com/tassis/rootlet/internal/settings"
)

const (
	maxLogLines      = 10_000
	maxLogBatchLines = 1_000
	stopTimeout      = 30 * time.Second
)

type RCONStatus struct {
	Enabled     bool   `json:"enabled"`
	Connected   bool   `json:"connected"`
	Address     string `json:"address,omitempty"`
	LastError   string `json:"lastError,omitempty"`
	LastCheck   string `json:"lastCheck,omitempty"`
	PlayerCount int    `json:"playerCount"`
	MaxPlayers  int    `json:"maxPlayers"`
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
	Cursor  uint64   `json:"cursor"`
	Lines   []string `json:"lines"`
	Reset   bool     `json:"reset"`
	HasMore bool     `json:"hasMore"`
}

type Manager struct {
	root          string
	mu            sync.Mutex
	instanceMu    sync.Mutex
	settingsMu    sync.Mutex
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	stopCommand   string
	driver        string
	startedAt     time.Time
	logs          *logBuffer
	status        string
	players       []string
	rcon          RCONStatus
	rconClient    *rootletrcon.Client
	lastRCONCheck time.Time
	stopDeadline  time.Time
	javaMu        sync.RWMutex
	javaInventory JavaRuntimeInventory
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

	javaInventory, err := newLocalJavaRuntimeInventory(absRoot)
	if err != nil {
		return nil, fmt.Errorf("initialize Java runtime inventory: %w", err)
	}
	return &Manager{
		root:          absRoot,
		logs:          newLogBuffer(),
		status:        "offline",
		players:       []string{},
		rconClient:    &rootletrcon.Client{Timeout: 2 * time.Second, IdleTimeout: 100 * time.Millisecond},
		javaInventory: javaInventory,
	}, nil
}

func newLocalJavaRuntimeInventory(root string) (JavaRuntimeInventory, error) {
	store, err := rootsettings.New(root)
	if err != nil {
		return nil, err
	}
	return runtimejava.NewService(func() (string, error) {
		document, err := store.Load()
		if err != nil {
			return "", err
		}
		return document.Java.EffectiveManagedDirectory, nil
	}, runtimejava.NewDiscoverer(), nil, nil), nil
}

// SetJavaRuntimeInventory makes launch resolution share the application's local inventory provider.
func (m *Manager) SetJavaRuntimeInventory(provider JavaRuntimeInventory) {
	if provider == nil {
		return
	}
	m.javaMu.Lock()
	m.javaInventory = provider
	m.javaMu.Unlock()
}

func (m *Manager) localJavaRuntimeInventory() JavaRuntimeInventory {
	m.javaMu.RLock()
	provider := m.javaInventory
	m.javaMu.RUnlock()
	return provider
}

func (m *Manager) Root() string {
	return m.root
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
	state := m.loadInstanceState(context.Background())
	if state.manifestError != nil {
		return fmt.Errorf("resolve instance launch: %w", state.manifestError)
	}
	if state.configError != nil {
		return fmt.Errorf("resolve instance launch: %w", state.configError)
	}
	if state.launchError != nil {
		return fmt.Errorf("resolve instance launch: %w", state.launchError)
	}
	cmd := exec.Command(state.spec.Command, state.spec.Args...)
	cmd.Dir = state.spec.Dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open server input: %w", err)
	}
	cmd.Stdout = m.logs
	cmd.Stderr = m.logs
	previousLogs := m.logs.reset()

	if err := cmd.Start(); err != nil {
		m.logs.restore(previousLogs)
		stdin.Close()
		m.status = "offline"
		return fmt.Errorf("start server: %w", err)
	}

	m.cmd = cmd
	m.stdin = stdin
	m.stopCommand = state.stopCommand
	m.driver = state.document.Service.Type
	m.startedAt = time.Now()
	m.status = "starting"
	m.stopDeadline = time.Time{}
	m.logs.Append(fmt.Sprintf("[Rootlet] Started %s with PID %d", state.target, cmd.Process.Pid))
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
	command := m.stopCommand
	driver := m.driver
	timeout := stopTimeout
	m.stopDeadline = time.Now().Add(timeout)
	m.mu.Unlock()

	settings := m.rconSettings()
	if driver != CustomDriverID && settings.enabled && settings.password != "" {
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
		if _, err := io.WriteString(stdin, command+"\n"); err == nil {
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
		m.stopDeadline = time.Time{}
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
	driver := m.driver
	m.mu.Unlock()
	if status == "offline" || status == "stopping" {
		return errors.New("server is not accepting commands")
	}

	settings := m.rconSettings()
	if driver != CustomDriverID && settings.enabled && settings.password != "" {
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
	stopped := false
	if m.cmd == cmd {
		stopped = true
		m.cmd = nil
		m.stdin = nil
		m.stopCommand = ""
		m.driver = ""
		m.startedAt = time.Time{}
		m.status = "offline"
		m.stopDeadline = time.Time{}
		m.players = []string{}
		m.rcon.Connected = false
		m.rcon.PlayerCount = 0
	}
	m.mu.Unlock()
	if stopped {
		_ = m.rconClient.Close()
	}

	if err != nil {
		m.logs.Append("[Rootlet] Server exited: " + err.Error())
		return
	}
	m.logs.Append("[Rootlet] Server stopped")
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

type logBufferState struct {
	lines   []string
	partial string
	cursor  uint64
}

func newLogBuffer() *logBuffer {
	return &logBuffer{lines: make([]string, 0, maxLogLines)}
}

func (b *logBuffer) reset() logBufferState {
	b.mu.Lock()
	defer b.mu.Unlock()
	state := logBufferState{lines: append([]string(nil), b.lines...), partial: b.partial, cursor: b.cursor}
	b.lines = b.lines[:0]
	b.partial = ""
	b.cursor++
	return state
}

func (b *logBuffer) restore(state logBufferState) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines[:0], state.lines...)
	b.partial = state.partial
	b.cursor = state.cursor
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
	offset := int(after - start)
	end := min(offset+maxLogBatchLines, len(b.lines))
	lines := append([]string{}, b.lines[offset:end]...)
	cursor := start + uint64(end)
	return LogBatch{Cursor: cursor, Lines: lines, Reset: reset, HasMore: cursor < b.cursor}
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
