package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	ownedprocess "github.com/tassis/rootlet/internal/process"
	"github.com/tassis/rootlet/internal/provider"
	rootletinstance "github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

const (
	maxLogLines      = 10_000
	maxLogBatchLines = 1_000
	stopTimeout      = 30 * time.Second
)

type SetupIncompleteError = rootletinstance.SetupIncompleteError
type UnsupportedCapabilityError = rootletinstance.UnsupportedCapabilityError
type OperationInProgressError = rootletinstance.OperationInProgressError

var (
	ErrSetupIncomplete       = rootletinstance.ErrSetupIncomplete
	ErrUnsupportedCapability = rootletinstance.ErrUnsupportedCapability
	ErrOperationInProgress   = rootletinstance.ErrOperationInProgress
)

// Dependencies are composed by app. Runtime capabilities are fixed for the
// lifetime of the manager; reading readiness never obtains installation rights.
type Dependencies struct {
	JavaInventory    JavaRuntimeInventory
	JavaInstaller    JavaRuntimeInstaller
	Store            *instanceconfig.Store
	Configuration    *serverconfig.Service
	Game             provider.Services
	Providers        provider.ServicesLookup
	InstallerTimeout time.Duration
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

type RuntimeSnapshot struct {
	Status      string                       `json:"status"`
	PID         int                          `json:"pid,omitempty"`
	StartedAt   string                       `json:"startedAt,omitempty"`
	MaxPlayers  int                          `json:"maxPlayers"`
	Players     []string                     `json:"players"`
	RCON        RCONStatus                   `json:"rcon"`
	Preparation *PreparationProgressSnapshot `json:"preparation,omitempty"`
}

type LogBatch struct {
	Cursor  uint64   `json:"cursor"`
	Lines   []string `json:"lines"`
	Reset   bool     `json:"reset"`
	HasMore bool     `json:"hasMore"`
}

type Manager struct {
	game      provider.Services
	providers provider.ServicesLookup
	root      string
	mu        sync.Mutex
	// instanceMu is the configuration mutation gate. Code needing both locks
	// must acquire instanceMu before mu.
	instanceMu              sync.Mutex
	instanceStore           *instanceconfig.Store
	instanceIO              *serverconfig.Service
	cmd                     *ownedprocess.Handle
	stdin                   io.WriteCloser
	stopPolicy              rootletinstance.StopPolicy
	gameActive              bool
	startedAt               time.Time
	logs                    *logBuffer
	status                  string
	players                 []string
	rcon                    RCONStatus
	lastRCONCheck           time.Time
	stopDeadline            time.Time
	javaMu                  sync.RWMutex
	javaInventory           JavaRuntimeInventory
	javaInstaller           JavaRuntimeInstaller
	managedInstallerTimeout time.Duration
	preparationError        string
	preparation             *PreparationProgressSnapshot
	preparationCount        uint64
}

// New takes already-composed services. It never constructs a game or runtime.
func New(root string, dependencies Dependencies) (*Manager, error) {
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

	if dependencies.Store == nil || dependencies.Configuration == nil {
		return nil, errors.New("instance configuration services are required")
	}
	if filepath.Dir(filepath.Dir(dependencies.Store.Path())) != absRoot {
		return nil, errors.New("instance configuration store belongs to a different root")
	}
	providers := dependencies.Providers
	if providers == nil {
		configured := dependencies.Game
		providers = func(kind string) (provider.Services, bool) {
			if configured.Kind == kind {
				return configured, true
			}
			_, err := dependencies.Store.Codec(kind)
			return provider.Services{}, err == nil
		}
	}
	installerTimeout := dependencies.InstallerTimeout
	if installerTimeout <= 0 {
		installerTimeout = defaultManagedInstallerTimeout
	}
	return &Manager{
		game:                    dependencies.Game,
		providers:               providers,
		root:                    absRoot,
		instanceStore:           dependencies.Store,
		instanceIO:              dependencies.Configuration,
		logs:                    newLogBuffer(),
		status:                  "offline",
		players:                 []string{},
		javaInventory:           dependencies.JavaInventory,
		javaInstaller:           dependencies.JavaInstaller,
		managedInstallerTimeout: installerTimeout,
	}, nil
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
	services := m.observationServices()
	m.mu.Lock()
	runtime := RuntimeSnapshot{
		Status:      m.status,
		Players:     append([]string{}, m.players...),
		RCON:        m.rcon,
		MaxPlayers:  m.rcon.MaxPlayers,
		Preparation: m.preparationSnapshotLocked(),
	}
	if m.cmd != nil {
		runtime.PID = m.cmd.PID()
		runtime.StartedAt = m.startedAt.UTC().Format(time.RFC3339)
	}
	m.mu.Unlock()
	if runtime.MaxPlayers <= 0 {
		runtime.MaxPlayers = 20
		if services.Launch != nil {
			runtime.MaxPlayers = services.Launch.Inspect().MaxPlayers
		}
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
	services, err := m.servicesFor(adopted.Document.Definition.Kind)
	if err != nil {
		return err
	}
	if services.Launch != nil {
		if err := services.Launch.CheckStart(); err != nil {
			return err
		}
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
	if err := m.instanceStore.ValidateUsedUpdate(adopted.Document.Definition, state.document.Definition); err != nil {
		return fmt.Errorf("instance identity changed during preparation: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("start cancelled before launch: %w", err)
	}
	stagedLaunch, stagedTargets, err := StageLaunch(ctx, provider.StageRequest{Root: m.root, Definition: state.document.Definition, Local: state.document.Local, Spec: state.spec, Target: state.target}, state.services.Launch)
	if err != nil {
		return fmt.Errorf("secure final launch target: %w", err)
	}
	if err := ctx.Err(); err != nil {
		closeStagedInputs(stagedTargets)
		return fmt.Errorf("start cancelled after final staging: %w", err)
	}
	previousLogs := m.logs.reset()
	reservation, err := m.instanceIO.ReserveLaunch(state.configuration)
	if err != nil {
		closeStagedInputs(stagedTargets)
		m.logs.restore(previousLogs)
		return err
	}
	cmd, err := ownedprocess.Start(stagedLaunch.Spec, m.logs)
	if err != nil {
		if !ownedprocess.MayHaveExecuted(err) {
			err = errors.Join(err, reservation.CancelUnexecuted())
		}
		closeStagedInputs(stagedTargets)
		m.logs.restore(previousLogs)
		return err
	}

	m.mu.Lock()
	m.cmd = cmd
	m.game = state.services
	m.stdin = cmd.Input
	m.stopPolicy = state.stopPolicy
	m.gameActive = state.gameActive
	m.startedAt = time.Now()
	m.status = "starting"
	m.stopDeadline = time.Time{}
	started = true
	m.mu.Unlock()
	m.logs.Append(fmt.Sprintf("[Rootlet] Started %s with PID %d", state.target, cmd.PID()))
	go m.wait(cmd, stagedTargets)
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
	if err := ctx.Err(); err != nil {
		return err
	}
	if document.Definition.Setup.Mode != rootletinstance.SetupExternal {
		var err error
		document, state, err = m.instanceIO.LockIdentity(state)
		if err != nil {
			return err
		}
	}
	if _, _, err := m.prepareInstance(ctx, document, state); err != nil {
		services, _ := m.servicesFor(document.Definition.Kind)
		m.mu.Lock()
		m.preparationError = "Managed server preparation failed. Check the Rootlet logs and retry preparation."
		if services.PreparationError != nil {
			m.preparationError = services.PreparationError(err)
		}
		m.mu.Unlock()
		return fmt.Errorf("prepare instance: %w", err)
	}
	return nil
}

func (m *Manager) servicesFor(kind string) (provider.Services, error) {
	services, ok := m.providers(kind)
	if !ok || (services.Kind != "" && services.Kind != kind) {
		return provider.Services{}, &UnsupportedCapabilityError{Capability: "provider kind"}
	}
	return services, nil
}

func (m *Manager) observationServices() provider.Services {
	m.mu.Lock()
	owned, active := m.cmd != nil, m.game
	m.mu.Unlock()
	if owned {
		return active
	}
	document, _, err := m.instanceStore.Load()
	if err != nil {
		return provider.Services{}
	}
	services, _ := m.servicesFor(document.Definition.Kind)
	return services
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
	stdin := m.stdin
	policy := m.stopPolicy
	gameActive := m.gameActive
	services := m.game
	timeout := stopPolicyTimeout(policy)
	m.stopDeadline = time.Now().Add(timeout)
	m.mu.Unlock()

	settings := provider.ConsoleSettings{}
	if services.Console != nil {
		settings = services.Console.Settings()
	}
	if gameActive && settings.Enabled && settings.Password != "" {
		err := services.Console.RequestStop(ctx, settings)
		if err == nil {
			m.logs.Append("[Rootlet] Stop requested through RCON")
			if cmd != nil {
				go m.killAfter(cmd, timeout)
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
					go m.killAfter(cmd, timeout)
				}
				return nil
			}
		}
	case "terminate":
		if cmd != nil {
			if err := cmd.Signal(false); err == nil {
				m.logs.Append("[Rootlet] Graceful process termination requested")
			} else {
				m.logs.Append("[Rootlet] Graceful process termination failed: " + err.Error())
			}
			go m.killAfter(cmd, timeout)
			return nil
		}
	case "kill":
		if cmd != nil {
			if err := cmd.Signal(true); err == nil {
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
	gameActive := m.gameActive
	services := m.game
	m.mu.Unlock()
	if status == "offline" || status == "stopping" {
		return errors.New("server is not accepting commands")
	}

	settings := provider.ConsoleSettings{}
	if services.Console != nil {
		settings = services.Console.Settings()
	}
	if gameActive && settings.Enabled && settings.Password != "" {
		response, err := services.Console.Execute(ctx, settings, command)
		if err == nil {
			m.logs.Append("> " + command)
			if response != "" {
				m.logs.Append(response)
			}
			if observation, ok := services.Console.ObserveReply(command, response); ok {
				m.mu.Lock()
				m.players = observation.Players
				m.rcon.PlayerCount = observation.PlayerCount
				m.rcon.MaxPlayers = observation.MaxPlayers
				m.mu.Unlock()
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

func (m *Manager) wait(cmd *ownedprocess.Handle, stagedTargets []ownedprocess.StagedInput) {
	err, ownershipErr := cmd.Wait()
	closeStagedInputs(stagedTargets)

	m.mu.Lock()
	stopped := false
	services := m.game
	if m.cmd == cmd {
		stopped = true
		m.cmd = nil
		m.stdin = nil
		m.stopPolicy = rootletinstance.StopPolicy{}
		m.gameActive = false
		m.startedAt = time.Time{}
		m.status = "offline"
		m.stopDeadline = time.Time{}
		m.players = []string{}
		m.rcon.Connected = false
		m.rcon.PlayerCount = 0
	}
	m.mu.Unlock()
	if stopped && services.Console != nil {
		_ = services.Console.Close()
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

func (m *Manager) killAfter(cmd *ownedprocess.Handle, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	<-timer.C

	m.mu.Lock()
	stillRunning := m.cmd == cmd && m.status == "stopping"
	m.mu.Unlock()
	if stillRunning {
		m.logs.Append("[Rootlet] Graceful stop timed out; terminating the server process")
		if err := cmd.Signal(true); err != nil {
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
