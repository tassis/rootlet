package minecraft

import (
	"context"
	"fmt"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
)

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
