package minecraft

import (
	"context"
	"fmt"
	"runtime"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
	runtimejava "github.com/tassis/rootlet/internal/java"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
)

const (
	preparationPending   = "pending"
	preparationRunning   = "running"
	preparationCompleted = "completed"
	preparationSkipped   = "skipped"
	preparationFailed    = "failed"
)

type PreparationPlanStep struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Detail   string `json:"detail"`
	Decision string `json:"decision"`
}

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
		return append(steps, m.buildManagedPreparationPlan(ctx, document)...)
	default:
		return steps
	}
}

func (m *Manager) buildManagedPreparationPlan(ctx context.Context, document instanceconfig.Document) []PreparationPlanStep {
	platform := "managed platform"
	if document.Definition.Minecraft != nil && document.Definition.Minecraft.Platform != "" {
		platform = document.Definition.Minecraft.Platform
	}
	if _, supported := managedprovider.AdapterFor(platform); !supported {
		return []PreparationPlanStep{{
			ID: "platform-support", Label: "Managed platform unavailable", Detail: fmt.Sprintf("%s preparation is not available in this Rootlet build.", platform), Decision: "blocked",
		}}
	}
	managed := document.Local.Setup.Managed
	bundled := managed != nil && managed.InstallerInput.Source == "bundled"
	locked := managed != nil && managed.InstallerInput.ProviderArtifact != nil
	completed := managed != nil && managed.Completed
	providerDecision, providerDetail := "run", "Resolve and integrity-check the declared provider metadata."
	if locked {
		providerDecision, providerDetail = "skip", "Reuse the immutable provider artifact identity already locked by Rootlet."
	} else if bundled {
		providerDecision, providerDetail = "skip", "Use the immutable bundled installer adopted with the declaration."
	}
	cacheDecision, cacheDetail := "run", "Hash the cached provider artifact when present."
	downloadDecision, downloadDetail := "conditional", "Run only when no valid cached artifact exists."
	verifyDecision, verifyDetail := "run", "Require the provider-published digest before launch generation."
	if bundled {
		cacheDecision, cacheDetail = "skip", "Bundled installer bytes are read from the adopted Instance path."
		downloadDecision, downloadDetail = "skip", "Bundled installer bytes do not require a provider download."
		verifyDetail = "Require the adopted bundled SHA-256 before installer execution."
	}
	if completed && platform != "vanilla" {
		cacheDecision, cacheDetail = "skip", "Preparation is committed; validate generated launch output without reacquiring installer bytes."
		downloadDecision, downloadDetail = "skip", "Preparation is committed; no installer download will run."
		verifyDecision = "skip"
		verifyDetail = "Preparation is committed; installer verification is not repeated."
	}
	steps := []PreparationPlanStep{
		{ID: "provider-metadata", Label: "Resolve provider metadata", Detail: providerDetail, Decision: providerDecision},
		{ID: "artifact-cache", Label: "Check verified artifact cache", Detail: cacheDetail, Decision: cacheDecision},
		{ID: "artifact-download", Label: "Download provider artifact", Detail: downloadDetail, Decision: downloadDecision},
		{ID: "artifact-verify", Label: "Verify installer artifact", Detail: verifyDetail, Decision: verifyDecision},
	}
	installerDecision, installerDetail := "run", fmt.Sprintf("Run the verified %s installer without starting the server.", platform)
	if platform == "vanilla" {
		installerDecision, installerDetail = "skip", "Not required for Vanilla; no installer will run."
	} else if completed {
		installerDecision, installerDetail = "skip", "Preparation is committed; validate generated launch output without rerunning the installer."
	}
	steps = append(steps, PreparationPlanStep{
		ID: "installer-execute", Label: "Run verified installer", Detail: installerDetail, Decision: installerDecision,
	})
	steps = append(steps, PreparationPlanStep{
		ID: "launch-discovery", Label: "Discover launch target", Detail: "Create the Rootlet-owned launch description without starting the server.", Decision: "run",
	})
	steps = append(steps, m.buildJavaPreparationPlan(ctx, document)...)
	return append(steps, PreparationPlanStep{
		ID: "commit", Label: "Commit preparation", Detail: "Persist completion only after every required operation succeeds.", Decision: "run",
	})
}

func (m *Manager) buildJavaPreparationPlan(ctx context.Context, document instanceconfig.Document) []PreparationPlanStep {
	process, local := document.Definition.Process.Java, document.Local.Java
	if process == nil || local == nil {
		return javaInstallationSteps("skip", "This launch does not require managed Java installation.")
	}
	if local.Runtime != "auto" {
		detail := fmt.Sprintf("Keep the explicit runtime selection %q; Rootlet will not install or replace it.", local.Runtime)
		return append([]PreparationPlanStep{{ID: "java-inspect", Label: "Preserve selected Java runtime", Detail: detail, Decision: "skip"}}, javaInstallationSteps("skip", detail)...)
	}
	providerMajor, _ := lockedManagedJavaMajor(document.Definition, document.Local)
	required := effectiveJavaMajor(process.MinimumVersion, providerMajor)
	providerLocked := document.Local.Setup.Managed != nil && document.Local.Setup.Managed.InstallerInput.ProviderArtifact != nil
	if required == nil {
		detail := "Provider metadata will determine whether an exact Java runtime is required."
		return append([]PreparationPlanStep{{ID: "java-inspect", Label: "Inspect installed Java runtimes", Detail: detail, Decision: "run"}}, javaInstallationSteps("conditional", detail)...)
	}
	detail := fmt.Sprintf("Scan for a valid exact Java %d runtime.", *required)
	decision := "run"
	installDetail := fmt.Sprintf("Install Eclipse Temurin %d because no valid exact runtime is currently available.", *required)
	inventory, inventoryErr := m.localJavaRuntimeInventory().LocalInventory(ctx)
	if !providerLocked {
		decision = "conditional"
		if inventoryErr == nil && hasExactJavaRuntime(inventory, *required) {
			installDetail = fmt.Sprintf("Java %d is available; provider metadata will confirm whether that exact major can be reused.", *required)
		} else {
			installDetail = "Provider metadata will confirm the exact Java major; install it only when no valid exact runtime is available."
		}
	} else if inventoryErr == nil && hasExactJavaRuntime(inventory, *required) {
		decision = "skip"
		installDetail = fmt.Sprintf("Java %d is already available; reuse it without downloading Java.", *required)
	} else if inventoryErr != nil {
		decision = "conditional"
		installDetail = fmt.Sprintf("Rescan Java %d during preparation; install it only if still unavailable.", *required)
	}
	return append([]PreparationPlanStep{{ID: "java-inspect", Label: "Inspect installed Java runtimes", Detail: detail, Decision: "run"}}, javaInstallationSteps(decision, installDetail)...)
}

func javaInstallationSteps(decision, detail string) []PreparationPlanStep {
	return []PreparationPlanStep{
		{ID: "java-catalog", Label: "Resolve Java package", Detail: detail, Decision: decision},
		{ID: "java-download", Label: "Download Java runtime", Detail: detail, Decision: decision},
		{ID: "java-extract", Label: "Extract Java runtime", Detail: detail, Decision: decision},
		{ID: "java-validate", Label: "Validate Java runtime", Detail: detail, Decision: decision},
		{ID: "java-activate", Label: "Activate Java runtime", Detail: detail, Decision: decision},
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

func (m *Manager) recordManagedProgress(update managedprovider.ProgressUpdate) {
	id := string(update.Stage)
	state := string(update.State)
	unit := ""
	if update.Total > 0 {
		unit = "bytes"
	}
	m.updatePreparationStep(id, state, update.Action, update.Completed, update.Total, unit)
}

func (m *Manager) recordJavaProgress(update runtimejava.ProgressUpdate) {
	id := "java-" + string(update.Stage)
	state := string(update.State)
	unit := ""
	if update.Total > 0 {
		unit = "bytes"
	}
	m.updatePreparationStep(id, state, update.Action, update.Completed, update.Total, unit)
}
