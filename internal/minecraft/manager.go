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

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
	runtimejava "github.com/tassis/rootlet/internal/java"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
	rootletrcon "github.com/tassis/rootlet/internal/rcon"
	rootsettings "github.com/tassis/rootlet/internal/settings"
)

const (
	maxLogLines       = 10_000
	maxLogBatchLines  = 1_000
	stopTimeout       = 30 * time.Second
	versionCatalogTTL = 15 * time.Minute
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
	Status      string                       `json:"status"`
	PID         int                          `json:"pid,omitempty"`
	StartedAt   string                       `json:"startedAt,omitempty"`
	MaxPlayers  int                          `json:"maxPlayers"`
	Players     []string                     `json:"players"`
	RCON        RCONStatus                   `json:"rcon"`
	Preparation *PreparationProgressSnapshot `json:"preparation,omitempty"`
}

type MinecraftVersionCatalog struct {
	LatestRelease string   `json:"latestRelease"`
	Versions      []string `json:"versions"`
	Stale         bool     `json:"stale"`
}

type LogBatch struct {
	Cursor  uint64   `json:"cursor"`
	Lines   []string `json:"lines"`
	Reset   bool     `json:"reset"`
	HasMore bool     `json:"hasMore"`
}

type Manager struct {
	root string
	mu   sync.Mutex
	// instanceMu is the configuration mutation gate. Code needing both locks
	// must acquire instanceMu before mu.
	instanceMu              sync.Mutex
	instanceStore           *instanceconfig.Store
	instanceIO              *instanceconfig.Service
	settingsMu              sync.Mutex
	cmd                     *exec.Cmd
	processOwnership        managedProcessOwnership
	stdin                   io.WriteCloser
	stopPolicy              rootletinstance.StopPolicy
	minecraftKind           bool
	startedAt               time.Time
	logs                    *logBuffer
	status                  string
	players                 []string
	rcon                    RCONStatus
	rconClient              *rootletrcon.Client
	lastRCONCheck           time.Time
	stopDeadline            time.Time
	javaMu                  sync.RWMutex
	javaInventory           JavaRuntimeInventory
	managedAcquirerMu       sync.RWMutex
	managedAcquirer         *managedprovider.Acquirer
	managedInstallerTimeout time.Duration
	versionCatalogMu        sync.Mutex
	versionCatalog          MinecraftVersionCatalog
	versionCatalogAt        time.Time
	preparationError        string
	preparation             *PreparationProgressSnapshot
	preparationCount        uint64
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
	instanceStore, err := instanceconfig.New(absRoot)
	if err != nil {
		return nil, fmt.Errorf("initialize instance configuration: %w", err)
	}
	instanceIO := instanceconfig.NewService(instanceStore)
	managedCache, err := managedprovider.NewCache(absRoot)
	if err != nil {
		return nil, fmt.Errorf("initialize managed provider cache: %w", err)
	}
	return &Manager{
		root:                    absRoot,
		instanceStore:           instanceStore,
		instanceIO:              instanceIO,
		logs:                    newLogBuffer(),
		status:                  "offline",
		players:                 []string{},
		rconClient:              &rootletrcon.Client{Timeout: 2 * time.Second, IdleTimeout: 100 * time.Millisecond},
		javaInventory:           javaInventory,
		managedAcquirer:         &managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(nil), Cache: managedCache, Lock: instanceIO},
		managedInstallerTimeout: defaultManagedInstallerTimeout,
	}, nil
}

func (m *Manager) SetManagedAcquirer(acquirer *managedprovider.Acquirer) {
	if acquirer != nil {
		m.managedAcquirerMu.Lock()
		m.managedAcquirer = acquirer
		m.managedAcquirerMu.Unlock()
		m.versionCatalogMu.Lock()
		m.versionCatalog = MinecraftVersionCatalog{}
		m.versionCatalogAt = time.Time{}
		m.versionCatalogMu.Unlock()
	}
}

func (m *Manager) MinecraftVersions(ctx context.Context) (MinecraftVersionCatalog, error) {
	m.versionCatalogMu.Lock()
	defer m.versionCatalogMu.Unlock()
	if m.versionCatalog.LatestRelease != "" && time.Since(m.versionCatalogAt) < versionCatalogTTL {
		return copyMinecraftVersionCatalog(m.versionCatalog), nil
	}
	m.managedAcquirerMu.RLock()
	acquirer := m.managedAcquirer
	m.managedAcquirerMu.RUnlock()
	if acquirer == nil || acquirer.HTTP == nil {
		return MinecraftVersionCatalog{}, errors.New("managed provider HTTP transport is not configured")
	}
	catalog, err := (managedprovider.Mojang{HTTP: acquirer.HTTP}).ReleaseCatalog(ctx)
	if err != nil {
		if m.versionCatalog.LatestRelease != "" {
			stale := copyMinecraftVersionCatalog(m.versionCatalog)
			stale.Stale = true
			return stale, nil
		}
		return MinecraftVersionCatalog{}, err
	}
	m.versionCatalog = MinecraftVersionCatalog{LatestRelease: catalog.LatestRelease, Versions: append([]string{}, catalog.Versions...)}
	m.versionCatalogAt = time.Now()
	return copyMinecraftVersionCatalog(m.versionCatalog), nil
}

func copyMinecraftVersionCatalog(catalog MinecraftVersionCatalog) MinecraftVersionCatalog {
	catalog.Versions = append([]string{}, catalog.Versions...)
	return catalog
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

func (m *Manager) PreviewInstanceExport() (instanceconfig.ExportPreview, error) {
	return m.instanceIO.ExportPreview()
}

func (m *Manager) OverwriteInstanceExport(request instanceconfig.ExportOverwriteRequest) (instanceconfig.ExportPreview, error) {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	if err := m.requireOfflineConfigurationMutation(); err != nil {
		return instanceconfig.ExportPreview{}, ErrInstanceConfigurationLocked
	}
	if _, err := m.instanceIO.OverwriteExport(request); err != nil {
		return instanceconfig.ExportPreview{}, err
	}
	return m.instanceIO.ExportPreview()
}

func (m *Manager) DiscoverScriptCandidates() ([]ScriptCandidate, error) {
	return discoverScriptCandidates(m.root)
}

func (m *Manager) Runtime() RuntimeSnapshot {
	m.mu.Lock()
	runtime := RuntimeSnapshot{
		Status:      m.status,
		Players:     append([]string{}, m.players...),
		RCON:        m.rcon,
		MaxPlayers:  m.rcon.MaxPlayers,
		Preparation: m.preparationSnapshotLocked(),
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

func (m *Manager) currentPreparationError() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.preparationError
}

func (m *Manager) clearPreparationError() {
	m.mu.Lock()
	m.preparationError = ""
	m.mu.Unlock()
}

func (m *Manager) clearPreparationHistory() {
	m.mu.Lock()
	m.preparationError = ""
	m.preparation = nil
	m.mu.Unlock()
}

func (m *Manager) Logs(after uint64) LogBatch {
	return m.logs.After(after)
}

func (m *Manager) Start() error {
	return m.StartContext(context.Background())
}

func (m *Manager) Prepare() error {
	return m.PrepareContext(context.Background())
}

func (m *Manager) PrepareContext(ctx context.Context) (resultErr error) {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	if err := m.beginPreparation(); err != nil {
		return err
	}
	defer func() {
		m.finishPreparationProgress(resultErr)
		m.finishPreparation()
	}()

	adopted, err := m.instanceIO.EnsureAdopted()
	if err != nil {
		return fmt.Errorf("resolve instance preparation: %w", err)
	}
	m.initializePreparation(ctx, adopted.Document)
	if err := m.runPreparation(ctx, adopted.Document, adopted.State); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("preparation cancelled after completion: %w", err)
	}
	return nil
}

func (m *Manager) StartContext(ctx context.Context) (resultErr error) {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	if err := m.requirePreparationAvailable(); err != nil {
		return err
	}

	adopted, err := m.instanceIO.EnsureAdopted()
	if err != nil {
		return fmt.Errorf("resolve instance launch: %w", err)
	}
	if adopted.Document.Definition.Kind == DriverID && !eulaAccepted(filepath.Join(m.root, "eula.txt")) {
		return ErrEULANotAccepted
	}
	if err := m.beginPreparation(); err != nil {
		return err
	}
	started := false
	defer func() {
		m.finishPreparationProgress(resultErr)
		if started {
			return
		}
		m.finishPreparation()
	}()
	m.initializePreparation(ctx, adopted.Document)
	if err := m.runPreparation(ctx, adopted.Document, adopted.State); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("start cancelled after preparation: %w", err)
	}
	m.finishPreparationProgress(nil)
	state := m.loadInstanceState(ctx)
	if state.missing {
		return errors.New("resolve instance launch: local instance configuration is missing")
	}
	if state.configError != nil {
		return fmt.Errorf("resolve instance launch: %w", state.configError)
	}
	if state.launchError != nil {
		return fmt.Errorf("resolve instance launch: %w", state.launchError)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("start cancelled before launch: %w", err)
	}
	stagedLaunch, stagedTargets, err := stageFinalLaunch(ctx, m.root, state)
	if err != nil {
		return fmt.Errorf("secure final launch target: %w", err)
	}
	cmd := exec.Command(stagedLaunch.Spec.Command, stagedLaunch.Spec.Args...)
	cmd.Dir = stagedLaunch.Spec.Dir
	configureManagedProcess(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		closeStagedInputs(stagedTargets)
		return fmt.Errorf("open server input: %w", err)
	}
	cmd.Stdout = m.logs
	cmd.Stderr = m.logs
	previousLogs := m.logs.reset()

	if err := cmd.Start(); err != nil {
		closeStagedInputs(stagedTargets)
		m.logs.restore(previousLogs)
		stdin.Close()
		return fmt.Errorf("start server: %w", err)
	}
	ownership, err := attachManagedProcess(cmd)
	if err != nil {
		closeStagedInputs(stagedTargets)
		m.logs.restore(previousLogs)
		stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("attach server process ownership: %w", err)
	}

	m.mu.Lock()
	m.cmd = cmd
	m.processOwnership = ownership
	m.stdin = stdin
	m.stopPolicy = state.stopPolicy
	m.minecraftKind = state.minecraftKind
	m.startedAt = time.Now()
	m.status = "starting"
	m.stopDeadline = time.Time{}
	started = true
	m.mu.Unlock()
	m.logs.Append(fmt.Sprintf("[Rootlet] Started %s with PID %d", state.target, cmd.Process.Pid))
	go m.wait(cmd, ownership, stagedTargets)
	return nil
}

func (m *Manager) beginPreparation() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.requirePreparationAvailableLocked(); err != nil {
		return err
	}
	m.status = "preparing"
	m.preparationCount++
	m.preparation = &PreparationProgressSnapshot{
		Attempt:       m.preparationCount,
		State:         preparationRunning,
		CurrentAction: "Loading Instance declaration",
		Steps:         []PreparationStepSnapshot{},
	}
	return nil
}

func (m *Manager) requirePreparationAvailable() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requirePreparationAvailableLocked()
}

func (m *Manager) requirePreparationAvailableLocked() error {
	if m.cmd != nil || m.status != "offline" || m.rcon.Connected {
		return &OperationInProgressError{Operation: "server runtime"}
	}
	return nil
}

func (m *Manager) finishPreparation() {
	m.mu.Lock()
	if m.cmd == nil && m.status == "preparing" {
		m.status = "offline"
	}
	m.mu.Unlock()
}

func (m *Manager) runPreparation(ctx context.Context, document instanceconfig.Document, state instanceconfig.State) error {
	m.clearPreparationError()
	if _, _, err := m.prepareInstance(ctx, document, state); err != nil {
		m.mu.Lock()
		m.preparationError = publicPreparationError(err)
		m.mu.Unlock()
		return fmt.Errorf("prepare instance: %w", err)
	}
	return nil
}

func publicPreparationError(err error) string {
	var integrityError *managedprovider.IntegrityError
	var policyError *managedprovider.PolicyError
	var javaIntegrityError *runtimejava.IntegrityError
	var javaExternalError *runtimejava.ExternalError
	var javaValidationError *runtimejava.ValidationError
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "Preparation was cancelled or timed out. Retry preparation."
	case errors.As(err, &integrityError):
		return "The managed provider artifact failed integrity verification. Retry preparation."
	case errors.As(err, &policyError):
		return "The provider response was rejected by Rootlet's security policy."
	case errors.Is(err, errJavaInstallerUnavailable):
		return "The provider-declared Java runtime is missing and automatic installation is unavailable. Configure Java and retry preparation."
	case errors.Is(err, runtimejava.ErrInstallLocked):
		return "Another Java installation is in progress. Wait for it to finish, then retry preparation."
	case errors.As(err, &javaIntegrityError):
		return "The required Java runtime failed integrity verification. Retry preparation."
	case errors.As(err, &javaExternalError):
		return "The required Java runtime could not be downloaded. Check network access and retry preparation."
	case errors.As(err, &javaValidationError):
		return "The required Java runtime did not pass local validation. Review Java settings and retry preparation."
	case errors.Is(err, instanceconfig.ErrConflict):
		return "Instance configuration changed during preparation. Review it and retry preparation."
	default:
		return "Managed server preparation failed. Check the Rootlet logs and retry preparation."
	}
}

func (m *Manager) Stop(ctx context.Context) error {
	m.mu.Lock()
	if m.cmd == nil {
		if m.status == "preparing" {
			m.mu.Unlock()
			return &OperationInProgressError{Operation: "preparation"}
		}
		m.mu.Unlock()
		return errors.New("server process is not owned by Rootlet")
	}
	if m.status == "stopping" {
		m.mu.Unlock()
		return &OperationInProgressError{Operation: "stop"}
	}
	previousStatus := m.status
	m.status = "stopping"
	cmd := m.cmd
	ownership := m.processOwnership
	stdin := m.stdin
	policy := m.stopPolicy
	minecraftKind := m.minecraftKind
	timeout := stopPolicyTimeout(policy)
	m.stopDeadline = time.Now().Add(timeout)
	m.mu.Unlock()

	settings := m.rconSettings()
	if minecraftKind && settings.enabled && settings.password != "" {
		_, err := m.executeRCON(ctx, settings, "stop")
		if err == nil {
			m.logs.Append("[Rootlet] Stop requested through RCON")
			if cmd != nil {
				go m.killAfter(cmd, ownership, timeout)
			}
			return nil
		}
		m.logs.Append("[Rootlet] RCON stop failed, using the configured stop policy: " + err.Error())
	}
	switch policy.Method {
	case "stdin":
		if stdin != nil && policy.Command != nil {
			if _, err := io.WriteString(stdin, *policy.Command+"\n"); err == nil {
				m.logs.Append("[Rootlet] Stop requested through stdin")
				if cmd != nil {
					go m.killAfter(cmd, ownership, timeout)
				}
				return nil
			}
		}
	case "terminate":
		if cmd != nil {
			if err := signalManagedProcess(cmd, ownership, false); err == nil {
				m.logs.Append("[Rootlet] Graceful process termination requested")
			} else {
				m.logs.Append("[Rootlet] Graceful process termination failed: " + err.Error())
			}
			go m.killAfter(cmd, ownership, timeout)
			return nil
		}
	case "kill":
		if cmd != nil {
			if err := signalManagedProcess(cmd, ownership, true); err == nil {
				m.logs.Append("[Rootlet] Forced process termination requested")
				return nil
			} else {
				m.logs.Append("[Rootlet] Forced process termination failed: " + err.Error())
			}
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
	minecraftKind := m.minecraftKind
	m.mu.Unlock()
	if status == "offline" || status == "stopping" {
		return errors.New("server is not accepting commands")
	}

	settings := m.rconSettings()
	if minecraftKind && settings.enabled && settings.password != "" {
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

func (m *Manager) wait(cmd *exec.Cmd, ownership managedProcessOwnership, stagedTargets []stagedSetupInput) {
	err := cmd.Wait()
	ownershipErr := closeManagedProcessOwnership(ownership)
	if ownershipErr != nil {
		ownershipErr = errors.Join(ownershipErr, signalManagedProcess(cmd, ownership, true), closeManagedProcessOwnership(ownership))
	}
	closeStagedInputs(stagedTargets)

	m.mu.Lock()
	stopped := false
	if m.cmd == cmd {
		stopped = true
		m.cmd = nil
		m.processOwnership = managedProcessOwnership{}
		m.stdin = nil
		m.stopPolicy = rootletinstance.StopPolicy{}
		m.minecraftKind = false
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

	if ownershipErr != nil {
		m.logs.Append("[Rootlet] Process ownership cleanup failed: " + ownershipErr.Error())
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

func (m *Manager) killAfter(cmd *exec.Cmd, ownership managedProcessOwnership, timeout time.Duration) {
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
		if err := signalManagedProcess(cmd, ownership, true); err != nil {
			m.logs.Append("[Rootlet] Forced process termination failed: " + err.Error())
		}
	}
}

func stopPolicyTimeout(policy rootletinstance.StopPolicy) time.Duration {
	if policy.TimeoutSeconds != nil && *policy.TimeoutSeconds > 0 {
		return time.Duration(*policy.TimeoutSeconds) * time.Second
	}
	return stopTimeout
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
