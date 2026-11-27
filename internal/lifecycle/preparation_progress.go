package lifecycle

import (
	"context"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"time"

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

// Preparation has its own read/notification channel. Runtime keeps its embedded
// snapshot for API compatibility, but byte updates never invalidate Runtime.
type PreparationSnapshot struct {
	Preparation *PreparationProgressSnapshot `json:"preparation"`
}

func (m *Manager) Preparation() PreparationSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return PreparationSnapshot{Preparation: m.preparationSnapshotLocked()}
}

const preparationUpdateInterval = time.Second

// gate serializes snapshot mutation plus publication against timer callbacks.
// Lock order: gate -> Manager.mu. Remaining fields are guarded by Manager.mu.
// Notifications never hold Manager.mu; at most one trailing timer, no queue.
type preparationUpdates struct {
	gate       sync.Mutex
	timer      *time.Timer
	last       time.Time
	generation uint64
	closed     bool
}

func (m *Manager) cancelPreparationUpdateLocked() {
	u := &m.preparationUpdates
	u.generation++
	if u.timer != nil {
		u.timer.Stop()
		u.timer = nil
	}
}

// Call while updating the actual snapshot; publish only after releasing mu.
// Boundaries bypass the limiter. Numeric updates within the interval retain a
// single trailing notification even when the producer sends nothing afterward.
func (m *Manager) queuePreparationUpdateLocked(boundary bool) bool {
	u := &m.preparationUpdates
	if u.closed {
		return false
	}
	remaining := preparationUpdateInterval - time.Since(u.last)
	if boundary || remaining <= 0 {
		m.cancelPreparationUpdateLocked()
		u.last = time.Now()
		return true
	}
	if u.timer == nil {
		generation := u.generation
		u.timer = time.AfterFunc(remaining, func() { m.flushPreparationUpdate(generation) })
	}
	return false
}

func (m *Manager) flushPreparationUpdate(generation uint64) {
	m.preparationUpdates.gate.Lock()
	defer m.preparationUpdates.gate.Unlock()
	m.mu.Lock()
	u := &m.preparationUpdates
	if u.closed || generation != u.generation {
		m.mu.Unlock()
		return
	}
	u.timer = nil
	u.last = time.Now()
	m.mu.Unlock()
	m.notifyUpdates(UpdatePreparation)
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
	m.preparationUpdates.gate.Lock()
	defer m.preparationUpdates.gate.Unlock()
	m.mu.Lock()
	before := m.preparationSnapshotLocked()
	if m.preparation != nil && m.preparation.State == preparationRunning {
		m.preparation.Steps = steps
		m.preparation.CurrentStep = "load-instance"
		m.preparation.CurrentAction = "Loaded Instance declaration"
		m.updatePreparationStepLocked("load-instance", preparationCompleted, "Loaded Instance declaration", 0, 0, "")
	}
	changed := !reflect.DeepEqual(before, m.preparation)
	notify := changed && m.queuePreparationUpdateLocked(true)
	m.mu.Unlock()
	if notify {
		m.notifyUpdates(UpdatePreparation)
	}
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
	m.preparationUpdates.gate.Lock()
	defer m.preparationUpdates.gate.Unlock()
	m.mu.Lock()
	changed, boundary := m.updatePreparationStepLocked(id, state, action, completed, total, unit)
	notify := changed && m.queuePreparationUpdateLocked(boundary)
	m.mu.Unlock()
	if notify {
		m.notifyUpdates(UpdatePreparation)
	}
}

func (m *Manager) updatePreparationStepLocked(id, state, action string, completed, total int64, unit string) (bool, bool) {
	if m.preparation == nil || m.preparation.State != preparationRunning {
		return false, false
	}
	for index := range m.preparation.Steps {
		step := &m.preparation.Steps[index]
		if step.ID != id {
			continue
		}
		before := *step
		beforeStep, beforeAction, beforePercent := m.preparation.CurrentStep, m.preparation.CurrentAction, m.preparation.Percent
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
		m.recalculatePreparationPercentLocked()
		boundary := before.State != step.State || before.Decision != step.Decision || before.Unit != step.Unit || beforeStep != m.preparation.CurrentStep || beforeAction != m.preparation.CurrentAction
		return before != *step || beforePercent != m.preparation.Percent || boundary, boundary
	}
	return false, false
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
	m.preparationUpdates.gate.Lock()
	defer m.preparationUpdates.gate.Unlock()
	m.mu.Lock()
	if m.preparation == nil || m.preparation.State != preparationRunning {
		m.mu.Unlock()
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
	} else {
		m.preparation.State = "succeeded"
		m.preparation.CurrentStep = "commit"
		m.preparation.CurrentAction = "Preparation complete"
		m.preparation.Percent = 100
	}
	m.queuePreparationUpdateLocked(true)
	m.mu.Unlock()
	m.notifyUpdates(UpdatePreparation | UpdateInstance)
}

func (m *Manager) preparationSnapshotLocked() *PreparationProgressSnapshot {
	if m.preparation == nil {
		return nil
	}
	copy := *m.preparation
	copy.Steps = append([]PreparationStepSnapshot{}, m.preparation.Steps...)
	return &copy
}
