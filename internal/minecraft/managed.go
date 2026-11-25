package minecraft

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
	runtimejava "github.com/tassis/rootlet/internal/java"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
)

var errJavaInstallerUnavailable = errors.New("managed Java installer is unavailable")

const defaultManagedInstallerTimeout = 30 * time.Minute

func (m *Manager) prepareManaged(ctx context.Context, document instanceconfig.Document, state instanceconfig.State) (instanceconfig.Document, instanceconfig.State, error) {
	if document.Definition.Minecraft == nil {
		m.updatePreparationStep("platform-support", preparationFailed, "Managed platform preparation is unavailable", 0, 0, "")
		return document, state, &UnsupportedCapabilityError{Capability: "managed preparation", Detail: "Minecraft metadata is required"}
	}
	adapter, supported := managedprovider.AdapterFor(document.Definition.Minecraft.Platform)
	if !supported {
		m.updatePreparationStep("platform-support", preparationFailed, "Managed platform preparation is unavailable", 0, 0, "")
		return document, state, &UnsupportedCapabilityError{Capability: "managed preparation", Detail: fmt.Sprintf("platform %q is unavailable in the current deployment slice", document.Definition.Minecraft.Platform)}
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
	platformVersion := ""
	if document.Definition.Minecraft.PlatformVersion != nil {
		platformVersion = *document.Definition.Minecraft.PlatformVersion
	}
	request := managedprovider.ResolveRequest{
		Expected:         state,
		Locked:           locked,
		MinecraftVersion: document.Definition.Minecraft.Version,
		PlatformVersion:  platformVersion,
		InstallerInput:   document.Local.Setup.Managed.InstallerInput,
		Completed:        document.Local.Setup.Managed.Completed,
	}
	if document.Definition.Process.Java != nil {
		request.JavaMinimum = document.Definition.Process.Java.MinimumVersion
	}
	resolved, err := adapter.Resolve(ctx, acquirer, request)
	if err != nil {
		return document, state, fmt.Errorf("resolve %s managed input: %w", document.Definition.Minecraft.Platform, err)
	}
	if err := m.ensureManagedJavaRuntime(ctx, document.Definition.Process.Java, document.Local.Java, resolved.JavaMajor); err != nil {
		return document, state, fmt.Errorf("prepare Java runtime: %w", err)
	}
	installerTimeout := m.managedInstallerTimeout
	if installerTimeout <= 0 {
		installerTimeout = defaultManagedInstallerTimeout
	}
	prepareRequest := managedprovider.PrepareRequest{Root: m.root, Timeout: installerTimeout}
	var stagedInstaller stagedSetupInput
	if resolved.Installer != nil {
		java, err := m.resolvePreparedManagedJava(ctx, document.Definition.Process.Java, document.Local.Java, resolved.JavaMajor)
		if err != nil {
			return document, state, fmt.Errorf("resolve installer Java runtime: %w", err)
		}
		if resolved.Installer.Source == "bundled" {
			m.updatePreparationStep("artifact-cache", preparationSkipped, "Bundled installer does not use the provider cache", 0, 0, "")
			m.updatePreparationStep("artifact-download", preparationSkipped, "Bundled installer does not require a provider download", 0, 0, "")
			m.updatePreparationStep("artifact-verify", preparationRunning, "Verifying bundled installer", 0, 0, "")
		}
		stagedInstaller, err = m.stageManagedInstaller(ctx, *resolved.Installer)
		if err != nil {
			return document, state, fmt.Errorf("stage managed installer: %w", err)
		}
		if resolved.Installer.Source == "bundled" {
			m.updatePreparationStep("artifact-verify", preparationCompleted, "Verified bundled installer", 0, 0, "")
		}
		defer stagedInstaller.Close()
		prepareRequest.JavaExecutable = java.Executable
		prepareRequest.InstallerPath = stagedInstaller.Path
		prepareRequest.Run = func(runCtx context.Context, command string, arguments []string, directory string) error {
			timeoutCtx, cancel := context.WithTimeout(runCtx, prepareRequest.Timeout)
			defer cancel()
			return runPreparationCommand(timeoutCtx, command, arguments, directory, io.Discard)
		}
	}
	launch, err := adapter.Prepare(ctx, resolved, prepareRequest)
	if err != nil {
		return document, state, fmt.Errorf("prepare %s launch: %w", document.Definition.Minecraft.Platform, err)
	}
	m.updatePreparationStep("launch-discovery", preparationCompleted, "Generated Rootlet-owned launch target", 0, 0, "")
	alreadyCompleted := document.Local.Setup.Managed != nil && document.Local.Setup.Managed.Completed
	commitAction := "Committing preparation"
	if alreadyCompleted {
		commitAction = "Validating committed preparation"
	}
	m.updatePreparationStep("commit", preparationRunning, commitAction, 0, 0, "")
	completed, next, err := m.instanceIO.CommitManagedCompletion(resolved.State, launch)
	if err != nil {
		return document, state, fmt.Errorf("commit %s completion: %w", document.Definition.Minecraft.Platform, err)
	}
	if alreadyCompleted {
		m.updatePreparationStep("commit", preparationSkipped, "Preparation was already committed", 0, 0, "")
		return completed, next, nil
	}
	m.updatePreparationStep("commit", preparationCompleted, "Preparation committed", 0, 0, "")
	return completed, next, nil
}

func (m *Manager) resolvePreparedManagedJava(ctx context.Context, process *rootletinstance.JavaProcess, local *rootletinstance.JavaLocalState, providerMajor *int) (runtimejava.Descriptor, error) {
	if process == nil || local == nil {
		return runtimejava.Descriptor{}, errors.New("managed installer requires Java process configuration")
	}
	effective := *process
	effective.MinimumVersion = effectiveJavaMajor(effective.MinimumVersion, providerMajor)
	selected, _, err := resolveDefinitionJavaRuntime(ctx, effective, *local, m.localJavaRuntimeInventory())
	if err == nil && effective.MinimumVersion != nil && selected.Major < *effective.MinimumVersion {
		return runtimejava.Descriptor{}, fmt.Errorf("Java runtime %q provides Java %d but managed installer requires Java %d or newer", selected.ID, selected.Major, *effective.MinimumVersion)
	}
	return selected, err
}

func (m *Manager) stageManagedInstaller(ctx context.Context, installer managedprovider.ResolvedInstaller) (stagedSetupInput, error) {
	switch installer.Source {
	case "bundled":
		if installer.Integrity.Algorithm != managedprovider.IntegritySHA256 {
			return stagedSetupInput{}, errors.New("bundled installer requires SHA-256 integrity")
		}
		return stageVerifiedSetupInput(ctx, m.root, installer.Path, installer.Integrity.Value)
	case "provider":
		relative, err := filepath.Rel(m.root, installer.Path)
		if err != nil || relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return stagedSetupInput{}, errors.New("provider installer cache path escapes the Instance root")
		}
		return stageInstanceFile(ctx, m.root, filepath.ToSlash(relative), &installer.Integrity, "installer-", 0)
	default:
		return stagedSetupInput{}, fmt.Errorf("unsupported managed installer source %q", installer.Source)
	}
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
	m.completeJavaInstallAcquisitionSteps(*required)
	m.updatePreparationStep("java-validate", preparationRunning, fmt.Sprintf("Confirming installed Java %d", *required), 0, 0, "")
	inventory, err = provider.LocalInventory(ctx)
	if err != nil {
		return fmt.Errorf("verify installed Java %d: %w", *required, err)
	}
	if !hasExactJavaRuntime(inventory, *required) {
		return &runtimejava.ValidationError{Message: fmt.Sprintf("installed Java %d did not appear as a valid local runtime", *required)}
	}
	m.updatePreparationStep("java-validate", preparationCompleted, fmt.Sprintf("Validated installed Java %d", *required), 0, 0, "")
	m.updatePreparationStep("java-activate", preparationCompleted, fmt.Sprintf("Activated Java %d", *required), 0, 0, "")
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

func (m *Manager) completeJavaInstallAcquisitionSteps(major int) {
	for _, id := range []string{"java-catalog", "java-download", "java-extract"} {
		m.updatePreparationStep(id, preparationCompleted, fmt.Sprintf("Prepared Java %d", major), 0, 0, "")
	}
}
