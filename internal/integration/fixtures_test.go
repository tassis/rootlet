package integration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/process"
	"github.com/tassis/rootlet/internal/provider"
	game "github.com/tassis/rootlet/internal/provider/minecraft"
	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
	java "github.com/tassis/rootlet/internal/runtime/java"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	"github.com/tassis/rootlet/internal/settings"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

type PreparationPlanStep = server.PreparationPlanStep
type PreparationStepSnapshot = lifecycle.PreparationStepSnapshot
type ConfigurationUpdate = lifecycle.ConfigurationUpdate
type RuntimeConfiguration = lifecycle.RuntimeConfiguration
type RuntimeSnapshot = lifecycle.RuntimeSnapshot
type Dependencies = lifecycle.Dependencies
type ReadinessCheck = server.ReadinessCheck
type LaunchSpec = server.LaunchSpec
type SetupIncompleteError = server.SetupIncompleteError

const ConfigurationValid = lifecycle.ConfigurationValid

const DriverID = game.DriverID

var publicPreparationError = game.PreparationError
var ErrSetupIncomplete = server.ErrSetupIncomplete
var ErrUnsupportedCapability = server.ErrUnsupportedCapability
var ErrInstanceConfigurationLocked = lifecycle.ErrInstanceConfigurationLocked

type instanceState struct {
	document serverstate.Document
	spec     server.LaunchSpec
	target   string
}

func stageFinalLaunch(ctx context.Context, root string, state instanceState) (lifecycle.ResolvedLaunch, []process.StagedInput, error) {
	return lifecycle.StageLaunch(ctx, provider.StageRequest{Root: root, Definition: state.document.Definition, Local: state.document.Local, Spec: state.spec, Target: state.target}, game.New(root, nil))
}
func closeStagedInputs(inputs []process.StagedInput) {
	for _, input := range inputs {
		_ = input.Close()
	}
}

var stageFinalTarget = process.StageFinalTarget
var runPreparationCommand = process.RunPreparationCommand

const preparationStagingDirectory = process.StagingDirectory

func NewManager(root string) (*Manager, error) {
	return NewManagerWithDependencies(root, Dependencies{})
}
func intPointer(value int) *int { return &value }
func stringPointerIfSet(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
func nonNilStrings(value []string) []string {
	if value == nil {
		return []string{}
	}
	return value
}

func resolveInstanceDefinitionWithInventoryForOS(ctx context.Context, root string, definition server.Definition, local server.LocalState, goos string, inventory java.InventoryProvider) (lifecycle.ResolvedLaunch, error) {
	return lifecycle.ResolveLaunch(ctx, root, definition, local, goos, inventory, game.New(root, nil))
}

var ErrEULANotAccepted = game.ErrEULANotAccepted
var errJavaInstallerUnavailable = game.ErrJavaInstallerUnavailable

// This fixture owns the composed graph. These are not accesses to Manager's
// private state; all operations use constructor dependencies and public APIs.
type Manager struct {
	*lifecycle.Manager
	instanceStore           *serverstate.Store
	instanceIO              *serverconfig.Service
	game                    provider.Services
	javaInventory           java.InventoryProvider
	javaInstaller           java.InstallerProvider
	managedInstallerTimeout time.Duration
	configuredTimeout       time.Duration
	root                    string
}

func NewManagerWithDependencies(root string, dependencies Dependencies) (*Manager, error) {
	store, err := serverstate.New(root, integrationCodecs)
	if err != nil {
		return nil, err
	}
	configuration := serverconfig.NewService(store)
	cache, err := managed.NewCache(root)
	if err != nil {
		return nil, err
	}
	p := game.New(root, &managed.Acquirer{HTTP: managed.NewHTTP(nil), Cache: cache, Lock: configuration})
	if dependencies.JavaInventory == nil {
		preferences, err := settings.New(root)
		if err != nil {
			return nil, err
		}
		dependencies.JavaInventory = java.NewService(func() (string, error) {
			value, err := preferences.Load()
			return value.Java.EffectiveManagedDirectory, err
		}, java.NewDiscoverer(), nil, nil)
	}
	fixture := &Manager{instanceStore: store, instanceIO: configuration, game: p.Services(), javaInventory: dependencies.JavaInventory, javaInstaller: dependencies.JavaInstaller, root: root, managedInstallerTimeout: dependencies.InstallerTimeout}
	if err := fixture.compose(); err != nil {
		return nil, err
	}
	return fixture, nil
}

func integrationCodecs(kind string) (server.KindCodec, bool) {
	if kind == game.DriverID {
		return game.NewCodec(), true
	}
	return server.GenericCodecs(kind)
}

func gameConfig(version, platform string, loader *string) json.RawMessage {
	data, _ := json.Marshal(game.Config{Version: version, Platform: platform, PlatformVersion: loader})
	return data
}

func (m *Manager) compose() error {
	if m.root == "" {
		return nil
	}
	if m.Manager != nil && m.Runtime().PID != 0 {
		return errors.New("cannot replace an active fixture")
	}
	manager, err := lifecycle.New(m.root, Dependencies{Store: m.instanceStore, Configuration: m.instanceIO, Game: m.game, JavaInventory: m.javaInventory, JavaInstaller: m.javaInstaller, InstallerTimeout: m.managedInstallerTimeout})
	if err != nil {
		return err
	}
	m.Manager, m.configuredTimeout = manager, m.managedInstallerTimeout
	return nil
}

func mustManager(t *testing.T, root string) *Manager {
	t.Helper()
	m, err := NewManagerWithDependencies(root, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := m.instanceIO.InspectManifest()
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Exists {
		if _, err := m.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceRoot}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *Manager) SetJavaDependencies(dependencies Dependencies) error {
	m.javaInventory, m.javaInstaller = dependencies.JavaInventory, dependencies.JavaInstaller
	return m.compose()
}

func (m *Manager) SetJavaRuntimeInventory(inventory java.InventoryProvider) error {
	return m.SetJavaDependencies(Dependencies{JavaInventory: inventory})
}
func (m *Manager) SetManagedAcquirer(acquirer *managed.Acquirer) {
	m.game.Preparer.(*game.Provider).SetManagedAcquirer(acquirer)
}
func (m *Manager) AcceptEULA() error {
	_, err := m.game.Actions.Invoke(context.Background(), "accept-eula", nil)
	return err
}
func (m *Manager) localJavaRuntimeInventory() java.InventoryProvider { return m.javaInventory }

func (m *Manager) rconSettings() provider.ConsoleSettings { return m.game.Console.Settings() }
func (m *Manager) executeRCON(ctx context.Context, settings provider.ConsoleSettings, command string) (string, error) {
	return m.game.Console.Execute(ctx, settings, command)
}

func (m *Manager) PrepareContext(ctx context.Context) error {
	if m.configuredTimeout != m.managedInstallerTimeout {
		if err := m.compose(); err != nil {
			return err
		}
	}
	return m.Manager.PrepareContext(ctx)
}

func (m *Manager) Prepare() error { return m.PrepareContext(context.Background()) }

func (m *Manager) request(document serverstate.Document) provider.PreparationRequest {
	return provider.PreparationRequest{Root: m.root, Document: document, Inventory: m.javaInventory, Installer: m.javaInstaller, Timeout: m.managedInstallerTimeout}
}

func (m *Manager) ensureManagedJavaRuntime(ctx context.Context, process *server.JavaProcess, local *server.JavaLocalState, major *int) error {
	return game.NewPreparation(m.request(serverstate.Document{})).EnsureJava(ctx, process, local, major)
}
func (m *Manager) resolvePreparedManagedJava(ctx context.Context, process *server.JavaProcess, local *server.JavaLocalState, major *int) (java.Descriptor, error) {
	return game.NewPreparation(m.request(serverstate.Document{})).ResolveJava(ctx, process, local, major)
}
func (m *Manager) buildPreparationPlan(ctx context.Context, document serverstate.Document) []server.PreparationPlanStep {
	return m.game.Preparer.Plan(ctx, m.request(document))
}

func resolveJavaDefinition(ctx context.Context, root string, definition server.Definition, local server.LocalState, goos string, inventory java.InventoryProvider, launch provider.LaunchProvider) (lifecycle.ResolvedLaunch, error) {
	return lifecycle.ResolveLaunch(ctx, root, definition, local, goos, inventory, launch)
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
func stopAndWait(t *testing.T, m *Manager) {
	t.Helper()
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for m.Runtime().Status != "offline" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if m.Runtime().Status != "offline" {
		t.Fatal("process not reaped")
	}
}
