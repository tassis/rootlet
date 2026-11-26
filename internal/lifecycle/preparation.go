package lifecycle

import (
	"context"
	"fmt"
	"time"

	"github.com/tassis/rootlet/internal/provider"
	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

const defaultManagedInstallerTimeout = 30 * time.Minute

func (m *Manager) preparationRequest(document instanceconfig.Document, state instanceconfig.State) provider.PreparationRequest {
	m.javaMu.RLock()
	inventory, installer := m.javaInventory, m.javaInstaller
	m.javaMu.RUnlock()
	return provider.PreparationRequest{Root: m.root, Document: document, State: state, Inventory: inventory, Installer: installer, Timeout: m.managedInstallerTimeout, Update: m.updatePreparationStep}
}

func (m *Manager) prepareManaged(ctx context.Context, document instanceconfig.Document, state instanceconfig.State) (instanceconfig.Document, instanceconfig.State, error) {
	services, err := m.servicesFor(document.Definition.Kind)
	if err != nil {
		return document, state, err
	}
	if services.Preparer == nil {
		return document, state, &UnsupportedCapabilityError{Capability: "managed preparation", Detail: "no game provider is configured"}
	}
	result, err := services.Preparer.Prepare(ctx, m.preparationRequest(document, state))
	if err != nil {
		return document, state, err
	}
	alreadyCompleted := document.Local.Setup.Managed != nil && document.Local.Setup.Managed.Completed
	action := "Committing preparation"
	if alreadyCompleted {
		action = "Validating committed preparation"
	}
	m.updatePreparationStep("commit", preparationRunning, action, 0, 0, "")
	completed, next, err := m.instanceIO.CommitManagedCompletion(result.State, result.Launch)
	if err != nil {
		return document, state, fmt.Errorf("commit provider preparation completion: %w", err)
	}
	if alreadyCompleted {
		m.updatePreparationStep("commit", preparationSkipped, "Preparation was already committed", 0, 0, "")
	} else {
		m.updatePreparationStep("commit", preparationCompleted, "Preparation committed", 0, 0, "")
	}
	return completed, next, nil
}

func (m *Manager) prepareInstance(ctx context.Context, document instanceconfig.Document, state instanceconfig.State) (instanceconfig.Document, instanceconfig.State, error) {
	switch document.Definition.Setup.Mode {
	case rootletinstance.SetupExternal:
		m.updatePreparationStep("external-setup", preparationSkipped, "External setup requires no Rootlet operation", 0, 0, "")
		return document, state, nil
	case rootletinstance.SetupManaged:
		return m.prepareManaged(ctx, document, state)
	case rootletinstance.SetupHook:
		m.updatePreparationStep("run-hook", preparationRunning, "Running verified setup hook", 0, 0, "")
		prepared, next, err := m.prepareHook(ctx, document, state)
		if err != nil {
			return prepared, next, err
		}
		m.updatePreparationStep("run-hook", preparationCompleted, "Verified setup hook completed", 0, 0, "")
		m.updatePreparationStep("commit", preparationCompleted, "Setup completion committed", 0, 0, "")
		return prepared, next, nil
	default:
		return document, state, fmt.Errorf("unsupported setup mode %q", document.Definition.Setup.Mode)
	}
}
