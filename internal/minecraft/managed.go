package minecraft

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
	runtimejava "github.com/tassis/rootlet/internal/java"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
)

var errJavaInstallerUnavailable = errors.New("managed Java installer is unavailable")

func (m *Manager) prepareManaged(ctx context.Context, document instanceconfig.Document, state instanceconfig.State) (instanceconfig.Document, instanceconfig.State, error) {
	if document.Definition.Minecraft == nil || document.Definition.Minecraft.Platform != "vanilla" {
		m.updatePreparationStep("platform-support", preparationFailed, "Managed platform preparation is unavailable", 0, 0, "")
		return document, state, &UnsupportedCapabilityError{Capability: "managed preparation", Detail: "only Vanilla is available in the current deployment slice"}
	}
	m.managedAcquirerMu.RLock()
	acquirer := m.managedAcquirer
	m.managedAcquirerMu.RUnlock()
	if acquirer == nil {
		return document, state, errors.New("managed provider is not configured")
	}
	var locked *managedprovider.Artifact
	if document.Local.Setup.Managed != nil && document.Local.Setup.Managed.InstallerInput.ProviderArtifact != nil {
		artifact := *document.Local.Setup.Managed.InstallerInput.ProviderArtifact
		locked = &artifact
	}
	ctx = managedprovider.WithProgress(ctx, m.recordManagedProgress)
	prepared, err := managedprovider.PrepareVanilla(ctx, acquirer, state, locked, document.Definition.Minecraft.Version)
	if err != nil {
		return document, state, fmt.Errorf("prepare Vanilla server: %w", err)
	}
	m.updatePreparationStep("generate-launch", preparationCompleted, "Generated Rootlet-owned launch target", 0, 0, "")
	if err := m.ensureManagedJavaRuntime(ctx, document.Definition.Process.Java, document.Local.Java, prepared.JavaMajor); err != nil {
		return document, state, fmt.Errorf("prepare Java runtime: %w", err)
	}
	if document.Local.Setup.Managed != nil && document.Local.Setup.Managed.Completed {
		if document.Local.Setup.Managed.GeneratedLaunch == nil || !reflect.DeepEqual(*document.Local.Setup.Managed.GeneratedLaunch, prepared.Launch) {
			return document, state, errors.New("completed Vanilla generated launch differs from the locked verified artifact")
		}
		m.updatePreparationStep("commit", preparationSkipped, "Preparation was already committed", 0, 0, "")
		return document, state, nil
	}
	m.updatePreparationStep("commit", preparationRunning, "Committing preparation", 0, 0, "")
	completed, next, err := m.instanceIO.CommitManagedCompletion(prepared.Acquisition.State, prepared.Launch)
	if err != nil {
		return document, state, fmt.Errorf("commit Vanilla completion: %w", err)
	}
	m.updatePreparationStep("commit", preparationCompleted, "Preparation committed", 0, 0, "")
	return completed, next, nil
}

func (m *Manager) ensureManagedJavaRuntime(ctx context.Context, process *rootletinstance.JavaProcess, local *rootletinstance.JavaLocalState, providerMajor *int) error {
	if process == nil || local == nil {
		m.skipJavaPreparation("Managed Java installation is not required")
		return nil
	}
	if local.Runtime != "auto" {
		m.skipJavaPreparation("Preserving the explicit Java runtime selection")
		return nil
	}
	required := effectiveJavaMajor(process.MinimumVersion, providerMajor)
	if required == nil {
		m.updatePreparationStep("java-inspect", preparationCompleted, "No exact Java major was declared", 0, 0, "")
		m.skipJavaInstallation("No exact Java major was declared")
		return nil
	}
	m.updatePreparationStep("java-inspect", preparationRunning, fmt.Sprintf("Scanning for Java %d", *required), 0, 0, "")
	provider := m.localJavaRuntimeInventory()
	inventory, err := provider.LocalInventory(ctx)
	if err != nil {
		return fmt.Errorf("scan installed Java runtimes: %w", err)
	}
	if hasExactJavaRuntime(inventory, *required) {
		m.updatePreparationStep("java-inspect", preparationCompleted, fmt.Sprintf("Reusing installed Java %d", *required), 0, 0, "")
		m.skipJavaInstallation(fmt.Sprintf("Java %d is already available", *required))
		return nil
	}
	m.updatePreparationStep("java-inspect", preparationCompleted, fmt.Sprintf("Java %d installation is required", *required), 0, 0, "")
	installer, ok := provider.(JavaRuntimeInstaller)
	if !ok {
		return fmt.Errorf("%w for required Java %d", errJavaInstallerUnavailable, *required)
	}
	ctx = runtimejava.WithProgress(ctx, m.recordJavaProgress)
	m.updatePreparationStep("java-catalog", preparationRunning, fmt.Sprintf("Resolving Eclipse Temurin %d", *required), 0, 0, "")
	if _, err := installer.Install(ctx, *required); err != nil {
		return fmt.Errorf("install required Java %d: %w", *required, err)
	}
	m.completeJavaInstallationSteps(*required)
	m.updatePreparationStep("java-validate", preparationRunning, fmt.Sprintf("Confirming installed Java %d", *required), 0, 0, "")
	inventory, err = provider.LocalInventory(ctx)
	if err != nil {
		return fmt.Errorf("verify installed Java %d: %w", *required, err)
	}
	if !hasExactJavaRuntime(inventory, *required) {
		return &runtimejava.ValidationError{Message: fmt.Sprintf("installed Java %d did not appear as a valid local runtime", *required)}
	}
	m.updatePreparationStep("java-validate", preparationCompleted, fmt.Sprintf("Validated installed Java %d", *required), 0, 0, "")
	return nil
}

func (m *Manager) skipJavaPreparation(reason string) {
	m.updatePreparationStep("java-inspect", preparationSkipped, reason, 0, 0, "")
	m.skipJavaInstallation(reason)
}

func (m *Manager) skipJavaInstallation(reason string) {
	for _, id := range []string{"java-catalog", "java-download", "java-extract", "java-validate", "java-activate"} {
		m.updatePreparationStep(id, preparationSkipped, reason, 0, 0, "")
	}
}

func (m *Manager) completeJavaInstallationSteps(major int) {
	for _, id := range []string{"java-catalog", "java-download", "java-extract", "java-validate", "java-activate"} {
		m.updatePreparationStep(id, preparationCompleted, fmt.Sprintf("Prepared Java %d", major), 0, 0, "")
	}
}
