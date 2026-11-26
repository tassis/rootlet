package lifecycle

import (
	"context"
	"fmt"
	"runtime"

	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

const (
	preparationPending   = "pending"
	preparationRunning   = "running"
	preparationCompleted = "completed"
	preparationSkipped   = "skipped"
	preparationFailed    = "failed"
)

type PreparationPlanStep = rootletinstance.PreparationPlanStep

type PreparationStepSnapshot struct {
	PreparationPlanStep
	State     string `json:"state"`
	Completed int64  `json:"completed,omitempty"`
	Total     int64  `json:"total,omitempty"`
	Unit      string `json:"unit,omitempty"`
}

type PreparationProgressSnapshot struct {
	Attempt       uint64                    `json:"attempt"`
	State         string                    `json:"state"`
	CurrentStep   string                    `json:"currentStep,omitempty"`
	CurrentAction string                    `json:"currentAction"`
	Percent       int                       `json:"percent"`
	Steps         []PreparationStepSnapshot `json:"steps"`
}

func (m *Manager) buildPreparationPlan(ctx context.Context, document instanceconfig.Document) []PreparationPlanStep {
	steps := []PreparationPlanStep{{
		ID: "load-instance", Label: "Load Instance declaration", Detail: "Use the adopted local declaration as preparation authority.", Decision: "run",
	}}
	switch document.Definition.Setup.Mode {
	case rootletinstance.SetupExternal:
		return append(steps, PreparationPlanStep{
			ID: "external-setup", Label: "No setup command", Detail: "External setup is already owned outside Rootlet.", Decision: "skip",
		})
	case rootletinstance.SetupHook:
		hook := document.Definition.Setup.Hook
		available := hook != nil && ((runtime.GOOS == "windows" && hook.Windows != nil) || (runtime.GOOS != "windows" && hook.Unix != nil))
		if !available {
			platform := "Unix"
			if runtime.GOOS == "windows" {
				platform = "Windows"
			}
			return append(steps, PreparationPlanStep{ID: "hook-support", Label: "Setup hook unavailable", Detail: fmt.Sprintf("No %s Hook target was declared for this host.", platform), Decision: "blocked"})
		}
		return append(steps,
			PreparationPlanStep{ID: "run-hook", Label: "Verify and run setup hook", Detail: "Execute the adopted verified setup bytes without starting the server.", Decision: "run"},
			PreparationPlanStep{ID: "commit", Label: "Commit setup completion", Detail: "Record completion only after the hook succeeds.", Decision: "run"},
		)
	case rootletinstance.SetupManaged:
		services, err := m.servicesFor(document.Definition.Kind)
		if err != nil || services.Preparer == nil {
			return append(steps, PreparationPlanStep{ID: "platform-support", Label: "Managed platform unavailable", Detail: "No game provider is configured.", Decision: "blocked"})
		}
		return append(steps, services.Preparer.Plan(ctx, m.preparationRequest(document, instanceconfig.State{}))...)
	default:
		return steps
	}
}

func (m *Manager) initializePreparation(ctx context.Context, document instanceconfig.Document) {
	plan := m.buildPreparationPlan(ctx, document)
	automaticJava := document.Local.Java != nil && document.Local.Java.Runtime == "auto"
	steps := make([]PreparationStepSnapshot, 0, len(plan))
	for _, step := range plan {
		if automaticJava && isJavaInstallationStep(step.ID) {
			step.Decision = "conditional"
		}
		state := preparationPending
		if step.Decision == "skip" || step.Decision == "blocked" {
			state = preparationSkipped
		}
		steps = append(steps, PreparationStepSnapshot{PreparationPlanStep: step, State: state})
	}
	m.mu.Lock()
	if m.preparation != nil && m.preparation.State == preparationRunning {
		m.preparation.Steps = steps
		m.preparation.CurrentStep = "load-instance"
		m.preparation.CurrentAction = "Loaded Instance declaration"
		m.updatePreparationStepLocked("load-instance", preparationCompleted, "Loaded Instance declaration", 0, 0, "")
	}
	m.mu.Unlock()
}

func isJavaInstallationStep(id string) bool {
	switch id {
	case "java-catalog", "java-download", "java-extract", "java-validate", "java-activate":
		return true
	default:
		return false
	}
}

func (m *Manager) updatePreparationStep(id, state, action string, completed, total int64, unit string) {
	m.mu.Lock()
	m.updatePreparationStepLocked(id, state, action, completed, total, unit)
	m.mu.Unlock()
}

func (m *Manager) updatePreparationStepLocked(id, state, action string, completed, total int64, unit string) {
	if m.preparation == nil || m.preparation.State != preparationRunning {
		return
	}
	for index := range m.preparation.Steps {
		step := &m.preparation.Steps[index]
		if step.ID != id {
			continue
		}
		if state == preparationRunning && step.Decision == "skip" {
			step.Decision = "run"
		}
		step.State = state
		if completed > 0 || total > 0 || unit != "" {
			step.Completed = completed
			step.Total = total
			step.Unit = unit
		}
		if action != "" {
			m.preparation.CurrentStep = id
			m.preparation.CurrentAction = action
		}
		break
	}
	m.recalculatePreparationPercentLocked()
}

func (m *Manager) recalculatePreparationPercentLocked() {
	if m.preparation == nil {
		return
	}
	var total, completed float64
	for _, step := range m.preparation.Steps {
		if step.Decision == "skip" || step.Decision == "blocked" {
			continue
		}
		total++
		switch step.State {
		case preparationCompleted, preparationSkipped:
			completed++
		case preparationRunning:
			if step.Total > 0 && step.Completed > 0 {
				fraction := float64(step.Completed) / float64(step.Total)
				if fraction > 1 {
					fraction = 1
				}
				completed += fraction
			}
		}
	}
	percent := 0
	if total > 0 {
		percent = int(completed * 100 / total)
	}
	if m.preparation.State == preparationRunning && percent >= 100 {
		percent = 99
	}
	if percent > m.preparation.Percent {
		m.preparation.Percent = percent
	}
}

func (m *Manager) finishPreparationProgress(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.preparation == nil || m.preparation.State != preparationRunning {
		return
	}
	if err != nil {
		m.preparation.State = preparationFailed
		m.preparation.CurrentAction = "Preparation failed"
		for index := range m.preparation.Steps {
			if m.preparation.Steps[index].ID == m.preparation.CurrentStep && m.preparation.Steps[index].State == preparationRunning {
				m.preparation.Steps[index].State = preparationFailed
			}
		}
		return
	}
	m.preparation.State = "succeeded"
	m.preparation.CurrentStep = "commit"
	m.preparation.CurrentAction = "Preparation complete"
	m.preparation.Percent = 100
}

func (m *Manager) preparationSnapshotLocked() *PreparationProgressSnapshot {
	if m.preparation == nil {
		return nil
	}
	copy := *m.preparation
	copy.Steps = append([]PreparationStepSnapshot{}, m.preparation.Steps...)
	return &copy
}
