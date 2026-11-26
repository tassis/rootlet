package minecraft

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/tassis/rootlet/internal/process"
	"github.com/tassis/rootlet/internal/provider"
	managedprovider "github.com/tassis/rootlet/internal/provider/minecraft/managed"
	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

var ErrJavaInstallerUnavailable = errors.New("managed Java installer is unavailable")

const defaultManagedInstallerTimeout = 30 * time.Minute

const (
	preparationRunning   = "running"
	preparationCompleted = "completed"
	preparationSkipped   = "skipped"
	preparationFailed    = "failed"
)

type Preparation struct {
	request  provider.PreparationRequest
	acquirer *managedprovider.Acquirer
}

func NewPreparation(request provider.PreparationRequest) *Preparation {
	return &Preparation{request: request}
}

func (p *Provider) Prepare(ctx context.Context, request provider.PreparationRequest) (provider.PreparationResult, error) {
	p.mu.Lock()
	acquirer := p.acquirer
	p.mu.Unlock()
	session := &Preparation{request: request, acquirer: acquirer}
	result, err := session.prepareManaged(ctx, request.Document, request.State)
	return result, ClassifyError(err)
}

func (m *Preparation) updatePreparationStep(id, state, action string, completed, total int64, unit string) {
	if m.request.Update != nil {
		m.request.Update(id, state, action, completed, total, unit)
	}
}

func (m *Preparation) prepareManaged(ctx context.Context, document instanceconfig.Document, state instanceconfig.State) (provider.PreparationResult, error) {
	config, configError := ReadConfig(document.Definition)
	if configError != nil {
		m.updatePreparationStep("platform-support", preparationFailed, "Managed platform preparation is unavailable", 0, 0, "")
		return provider.PreparationResult{}, &rootletinstance.UnsupportedCapabilityError{Capability: "managed preparation", Detail: "Minecraft metadata is required"}
	}
	adapter, supported := managedprovider.AdapterFor(config.Platform)
	if !supported {
		m.updatePreparationStep("platform-support", preparationFailed, "Managed platform preparation is unavailable", 0, 0, "")
		return provider.PreparationResult{}, &rootletinstance.UnsupportedCapabilityError{Capability: "managed preparation", Detail: fmt.Sprintf("platform %q is unavailable in the current deployment slice", config.Platform)}
	}
	acquirer := m.acquirer
	if acquirer == nil {
		return provider.PreparationResult{}, errors.New("managed provider is not configured")
	}
	var locked *managedprovider.Artifact
	if document.Local.Setup.Managed != nil && document.Local.Setup.Managed.InstallerInput.ProviderArtifact != nil {
		artifact := *document.Local.Setup.Managed.InstallerInput.ProviderArtifact
		locked = &artifact
	}
	ctx = managedprovider.WithProgress(ctx, m.recordManagedProgress)
	platformVersion := ""
	if config.PlatformVersion != nil {
		platformVersion = *config.PlatformVersion
	}
	request := managedprovider.ResolveRequest{
		Expected:         state,
		Locked:           locked,
		MinecraftVersion: config.Version,
		PlatformVersion:  platformVersion,
		InstallerInput:   document.Local.Setup.Managed.InstallerInput,
		Completed:        document.Local.Setup.Managed.Completed,
	}
	if document.Definition.Process.Java != nil {
		request.JavaMinimum = document.Definition.Process.Java.MinimumVersion
	}
	resolved, err := adapter.Resolve(ctx, acquirer, request)
	if err != nil {
		return provider.PreparationResult{}, fmt.Errorf("resolve %s managed input: %w", config.Platform, err)
	}
	if err := m.EnsureJava(ctx, document.Definition.Process.Java, document.Local.Java, resolved.JavaMajor); err != nil {
		return provider.PreparationResult{}, fmt.Errorf("prepare Java runtime: %w", err)
	}
	installerTimeout := m.request.Timeout
	if installerTimeout <= 0 {
		installerTimeout = defaultManagedInstallerTimeout
	}
	prepareRequest := managedprovider.PrepareRequest{Root: m.request.Root, Timeout: installerTimeout}
	var stagedInstaller process.StagedInput
	if resolved.Installer != nil {
		java, err := m.ResolveJava(ctx, document.Definition.Process.Java, document.Local.Java, resolved.JavaMajor)
		if err != nil {
			return provider.PreparationResult{}, fmt.Errorf("resolve installer Java runtime: %w", err)
		}
		if resolved.Installer.Source == "bundled" {
			m.updatePreparationStep("artifact-cache", preparationSkipped, "Bundled installer does not use the provider cache", 0, 0, "")
			m.updatePreparationStep("artifact-download", preparationSkipped, "Bundled installer does not require a provider download", 0, 0, "")
			m.updatePreparationStep("artifact-verify", preparationRunning, "Verifying bundled installer", 0, 0, "")
		}
		stagedInstaller, err = m.stageManagedInstaller(ctx, *resolved.Installer)
		if err != nil {
			return provider.PreparationResult{}, fmt.Errorf("stage managed installer: %w", err)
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
			return process.RunPreparationCommand(timeoutCtx, command, arguments, directory, io.Discard)
		}
	}
	launch, err := adapter.Prepare(ctx, resolved, prepareRequest)
	if err != nil {
		return provider.PreparationResult{}, fmt.Errorf("prepare %s launch: %w", config.Platform, err)
	}
	m.updatePreparationStep("launch-discovery", preparationCompleted, "Generated Rootlet-owned launch target", 0, 0, "")
	return provider.PreparationResult{Launch: launch, State: resolved.State}, nil
}

func (m *Preparation) ResolveJava(ctx context.Context, process *rootletinstance.JavaProcess, local *rootletinstance.JavaLocalState, providerMajor *int) (runtimejava.Descriptor, error) {
	if process == nil || local == nil {
		return runtimejava.Descriptor{}, errors.New("managed installer requires Java process configuration")
	}
	effective := *process
	effective.MinimumVersion = runtimejava.EffectiveMajor(effective.MinimumVersion, providerMajor)
	selection, err := runtimejava.SelectRuntime(ctx, runtimejava.SelectionRequest{RuntimeID: local.Runtime, MinimumVersion: effective.MinimumVersion}, m.request.Inventory)
	selected := selection.Runtime
	if err == nil && effective.MinimumVersion != nil && selected.Major < *effective.MinimumVersion {
		return runtimejava.Descriptor{}, fmt.Errorf("Java runtime %q provides Java %d but managed installer requires Java %d or newer", selected.ID, selected.Major, *effective.MinimumVersion)
	}
	return selected, err
}

func (m *Preparation) stageManagedInstaller(ctx context.Context, installer managedprovider.ResolvedInstaller) (process.StagedInput, error) {
	switch installer.Source {
	case "bundled":
		if installer.Integrity.Algorithm != managedprovider.IntegritySHA256 {
			return process.StagedInput{}, errors.New("bundled installer requires SHA-256 integrity")
		}
		return process.StageVerifiedSetupInput(ctx, m.request.Root, installer.Path, installer.Integrity.Value)
	case "provider":
		relative, err := filepath.Rel(m.request.Root, installer.Path)
		if err != nil || relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return process.StagedInput{}, errors.New("provider installer cache path escapes the Instance root")
		}
		return process.StageInstanceFile(ctx, m.request.Root, filepath.ToSlash(relative), &installer.Integrity, "installer-", 0)
	default:
		return process.StagedInput{}, fmt.Errorf("unsupported managed installer source %q", installer.Source)
	}
}

func (m *Preparation) EnsureJava(ctx context.Context, process *rootletinstance.JavaProcess, local *rootletinstance.JavaLocalState, providerMajor *int) error {
	if process == nil || local == nil {
		m.skipJavaPreparation("Managed Java installation is not required")
		return nil
	}
	if local.Runtime != "auto" {
		m.skipJavaPreparation("Preserving the explicit Java runtime selection")
		return nil
	}
	required := runtimejava.EffectiveMajor(process.MinimumVersion, providerMajor)
	if required == nil {
		m.updatePreparationStep("java-inspect", preparationCompleted, "No exact Java major was declared", 0, 0, "")
		m.skipJavaInstallation("No exact Java major was declared")
		return nil
	}
	m.updatePreparationStep("java-inspect", preparationRunning, fmt.Sprintf("Scanning for Java %d", *required), 0, 0, "")
	provider, installer := m.request.Inventory, m.request.Installer
	if provider == nil {
		return errors.New("Java runtime inventory is not configured")
	}
	inventory, err := provider.LocalInventory(ctx)
	if err != nil {
		return fmt.Errorf("scan installed Java runtimes: %w", err)
	}
	if runtimejava.HasExact(inventory, *required) {
		m.updatePreparationStep("java-inspect", preparationCompleted, fmt.Sprintf("Reusing installed Java %d", *required), 0, 0, "")
		m.skipJavaInstallation(fmt.Sprintf("Java %d is already available", *required))
		return nil
	}
	m.updatePreparationStep("java-inspect", preparationCompleted, fmt.Sprintf("Java %d installation is required", *required), 0, 0, "")
	if installer == nil {
		return fmt.Errorf("%w for required Java %d", ErrJavaInstallerUnavailable, *required)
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
	if !runtimejava.HasExact(inventory, *required) {
		return &runtimejava.ValidationError{Message: fmt.Sprintf("installed Java %d did not appear as a valid local runtime", *required)}
	}
	m.updatePreparationStep("java-validate", preparationCompleted, fmt.Sprintf("Validated installed Java %d", *required), 0, 0, "")
	m.updatePreparationStep("java-activate", preparationCompleted, fmt.Sprintf("Activated Java %d", *required), 0, 0, "")
	return nil
}

func (m *Preparation) skipJavaPreparation(reason string) {
	m.updatePreparationStep("java-inspect", preparationSkipped, reason, 0, 0, "")
	m.skipJavaInstallation(reason)
}

func (m *Preparation) skipJavaInstallation(reason string) {
	for _, id := range []string{"java-catalog", "java-download", "java-extract", "java-validate", "java-activate"} {
		m.updatePreparationStep(id, preparationSkipped, reason, 0, 0, "")
	}
}

func (m *Preparation) completeJavaInstallAcquisitionSteps(major int) {
	for _, id := range []string{"java-catalog", "java-download", "java-extract"} {
		m.updatePreparationStep(id, preparationCompleted, fmt.Sprintf("Prepared Java %d", major), 0, 0, "")
	}
}

func (m *Preparation) recordManagedProgress(update managedprovider.ProgressUpdate) {
	unit := ""
	if update.Total > 0 {
		unit = "bytes"
	}
	m.updatePreparationStep(string(update.Stage), string(update.State), update.Action, update.Completed, update.Total, unit)
}

func (m *Preparation) recordJavaProgress(update runtimejava.ProgressUpdate) {
	unit := ""
	if update.Total > 0 {
		unit = "bytes"
	}
	m.updatePreparationStep("java-"+string(update.Stage), string(update.State), update.Action, update.Completed, update.Total, unit)
}

func (p *Provider) JavaMajor(definition rootletinstance.Definition, local rootletinstance.LocalState) (*int, error) {
	if definition.Setup.Mode != rootletinstance.SetupManaged || local.Setup.Managed == nil || local.Setup.Managed.InstallerInput.ProviderArtifact == nil {
		return nil, nil
	}
	config, err := ReadConfig(definition)
	if err != nil {
		return nil, err
	}
	adapter, supported := managedprovider.AdapterFor(config.Platform)
	if !supported {
		return nil, nil
	}
	version := ""
	if config.PlatformVersion != nil {
		version = *config.PlatformVersion
	}
	major, err := adapter.LockedJavaMajor(*local.Setup.Managed.InstallerInput.ProviderArtifact, managedprovider.ResolveRequest{MinecraftVersion: config.Version, PlatformVersion: version})
	if err != nil {
		return nil, fmt.Errorf("read locked %s Java requirement: %w", config.Platform, err)
	}
	return major, nil
}

func PreparationError(err error) string {
	var integrityError *managedprovider.IntegrityError
	var policyError *managedprovider.PolicyError
	var javaIntegrityError *runtimejava.IntegrityError
	var javaExternalError *runtimejava.ExternalError
	var javaValidationError *runtimejava.ValidationError
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "Preparation was cancelled or timed out. Retry preparation."
	case errors.As(err, &integrityError):
		return "The managed provider artifact failed integrity verification. Retry preparation."
	case errors.As(err, &policyError):
		return "The provider response was rejected by Rootlet's security policy."
	case errors.Is(err, ErrJavaInstallerUnavailable):
		return "The provider-declared Java runtime is missing and automatic installation is unavailable. Configure Java and retry preparation."
	case errors.Is(err, runtimejava.ErrInstallLocked):
		return "Another Java installation is in progress. Wait for it to finish, then retry preparation."
	case errors.As(err, &javaIntegrityError):
		return "The required Java runtime failed integrity verification. Retry preparation."
	case errors.As(err, &javaExternalError):
		return "The required Java runtime could not be downloaded. Check network access and retry preparation."
	case errors.As(err, &javaValidationError):
		return "The required Java runtime did not pass local validation. Review Java settings and retry preparation."
	case errors.Is(err, instanceconfig.ErrConflict):
		return "Instance configuration changed during preparation. Review it and retry preparation."
	default:
		return "Managed server preparation failed. Check the Rootlet logs and retry preparation."
	}
}
