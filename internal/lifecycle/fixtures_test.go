package lifecycle

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/process"
	java "github.com/tassis/rootlet/internal/runtime/java"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	"github.com/tassis/rootlet/internal/settings"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

const preparationStagingDirectory = process.StagingDirectory

type stagedSetupInput = process.StagedInput

var stageVerifiedSetupInput = process.StageVerifiedSetupInput
var stageFinalTarget = process.StageFinalTarget
var runPreparationCommand = process.RunPreparationCommand

func NewManager(root string) (*Manager, error) {
	store, err := serverstate.New(root)
	if err != nil {
		return nil, err
	}
	preferences, err := settings.New(root)
	if err != nil {
		return nil, err
	}
	inventory := java.NewService(func() (string, error) {
		value, err := preferences.Load()
		return value.Java.EffectiveManagedDirectory, err
	}, java.NewDiscoverer(), nil, nil)
	return New(root, Dependencies{Store: store, Configuration: serverconfig.NewService(store), JavaInventory: inventory})
}

func preparationPlanStep(plan []PreparationPlanStep, id string) PreparationPlanStep {
	for _, step := range plan {
		if step.ID == id {
			return step
		}
	}
	return PreparationPlanStep{}
}
func intPointer(value int) *int { return &value }
func mustWrite(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func resolveInstanceDefinitionWithInventoryForOS(ctx context.Context, root string, definition server.Definition, local server.LocalState, goos string, inventory JavaRuntimeInventory) (ResolvedLaunch, error) {
	return ResolveLaunch(ctx, root, definition, local, goos, inventory, nil)
}

func saveLocalDefinition(t *testing.T, root string, definition server.Definition, local server.LocalState) serverstate.State {
	t.Helper()
	if local.Setup.Mode == "" {
		local.Setup = server.LocalSetup{Mode: server.SetupExternal, External: &server.ExternalLocalState{}}
	}
	store, err := serverstate.New(root)
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Save(serverstate.Document{FormatVersion: serverstate.FormatVersion, Definition: definition, Local: local}, serverstate.State{})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func localExecDefinition(command, stop string) server.Definition {
	return server.Definition{Kind: "generic-server", Setup: server.Setup{Mode: server.SetupExternal, External: &server.ExternalSetup{}}, Process: server.Process{Family: server.FamilyExec, Exec: &server.ExecProcess{Command: command, Args: []string{}}, Stop: server.StopPolicy{Method: "stdin", Command: &stop, TimeoutSeconds: intPointer(1)}}}
}

func waitForOffline(t *testing.T, manager *Manager) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for manager.Runtime().Status != "offline" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if manager.Runtime().Status != "offline" {
		t.Fatal("process not reaped")
	}
}
