package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/tassis/rootlet/internal/provider"
	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

var ErrInstanceConfigurationLocked = errors.New("stop the instance before changing instance configuration")

type DriverDescriptor struct {
	ID           string   `json:"id,omitempty"`
	Label        string   `json:"label,omitempty"`
	Capabilities []string `json:"capabilities"`
}

type LaunchSummary struct {
	Ready                bool     `json:"ready"`
	Type                 string   `json:"type,omitempty"`
	Java                 string   `json:"java,omitempty"`
	JavaRuntime          string   `json:"javaRuntime,omitempty"`
	JavaRuntimeSelection string   `json:"javaRuntimeSelection,omitempty"`
	JavaSource           string   `json:"javaSource,omitempty"`
	JavaVendor           string   `json:"javaVendor,omitempty"`
	JavaRuntimeVersion   string   `json:"javaRuntimeVersion,omitempty"`
	JavaVersion          int      `json:"javaVersion,omitempty"`
	InitialMemory        string   `json:"initialMemory,omitempty"`
	MaximumMemory        string   `json:"maximumMemory,omitempty"`
	JVMArgs              []string `json:"jvmArgs"`
	ServerArgs           []string `json:"serverArgs"`
	Target               string   `json:"target,omitempty"`
	ResolvedCommand      []string `json:"resolvedCommand"`
	Error                string   `json:"error,omitempty"`
	Warnings             []string `json:"warnings"`
}

type ReadinessCheck = rootletinstance.ReadinessCheck
type InstanceFact = rootletinstance.InstanceFact

type DeploymentArtifactSummary struct {
	ID        string `json:"id"`
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
}

type DeploymentSummary struct {
	State            string                     `json:"state"`
	Mode             string                     `json:"mode,omitempty"`
	Platform         string                     `json:"platform,omitempty"`
	Version          string                     `json:"version,omitempty"`
	Artifact         *DeploymentArtifactSummary `json:"artifact,omitempty"`
	GeneratedMode    string                     `json:"generatedMode,omitempty"`
	PreparationError string                     `json:"preparationError,omitempty"`
}

type InstanceSnapshot struct {
	Name            string                      `json:"name"`
	Root            string                      `json:"root"`
	Configuration   InstanceConfigurationStatus `json:"configuration"`
	Driver          DriverDescriptor            `json:"driver"`
	Launch          LaunchSummary               `json:"launch"`
	Readiness       []ReadinessCheck            `json:"readiness"`
	Facts           []InstanceFact              `json:"facts"`
	Configured      bool                        `json:"configured"`
	Deployment      DeploymentSummary           `json:"deployment"`
	PreparationPlan []PreparationPlanStep       `json:"preparationPlan"`
	Initialization  InitializationSummary       `json:"initialization"`
}

type InitializationSummary struct {
	State                string                       `json:"state"`
	ManifestExists       bool                         `json:"manifestExists"`
	ManifestValid        bool                         `json:"manifestValid"`
	ManifestInspectError string                       `json:"manifestInspectError,omitempty"`
	ManifestDiagnostics  []rootletinstance.Diagnostic `json:"manifestDiagnostics"`
}

type InstanceConfigurationStatus struct {
	IdentityLocked bool                         `json:"identityLocked"`
	State          string                       `json:"state"`
	Exists         bool                         `json:"exists"`
	Revision       *string                      `json:"revision"`
	Path           string                       `json:"path"`
	Diagnostics    []rootletinstance.Diagnostic `json:"diagnostics"`
}

type instanceState struct {
	document      instanceconfig.Document
	configuration instanceconfig.State
	spec          LaunchSpec
	launch        LaunchSummary
	target        string
	stopPolicy    rootletinstance.StopPolicy
	gameActive    bool
	services      provider.Services
	missing       bool
	configError   error
	configErrors  []rootletinstance.Diagnostic
	launchError   error
}

func (m *Manager) Instance() InstanceSnapshot {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	return m.instanceSnapshot(false)
}

func (m *Manager) InstanceWithManifestInspection() InstanceSnapshot {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	return m.instanceSnapshot(true)
}

func (m *Manager) instanceSnapshot(inspectManifest bool) InstanceSnapshot {
	state := m.loadInstanceState(context.Background())
	name := filepath.Base(m.root)
	if name == "." || name == string(filepath.Separator) {
		name = "Server Instance"
	}
	result := InstanceSnapshot{
		Name:            name,
		Root:            m.root,
		Readiness:       []ReadinessCheck{},
		Facts:           []InstanceFact{},
		Deployment:      DeploymentSummary{State: "uninitialized"},
		PreparationPlan: []PreparationPlanStep{},
		Initialization:  InitializationSummary{State: "empty", ManifestDiagnostics: []rootletinstance.Diagnostic{}},
		Driver: DriverDescriptor{
			Capabilities: []string{},
		},
		Launch: LaunchSummary{
			JVMArgs:         []string{},
			ServerArgs:      []string{},
			ResolvedCommand: []string{},
			Warnings:        []string{},
		},
		Configuration: InstanceConfigurationStatus{
			State: ConfigurationAbsent, Exists: state.configuration.Exists, Path: m.instanceStore.Path(), Diagnostics: []rootletinstance.Diagnostic{},
		},
	}
	result.Configuration.IdentityLocked = state.document.Local.IdentityInUse()
	if state.configuration.Revision != "" {
		revision := state.configuration.Revision
		result.Configuration.Revision = &revision
	}

	configurationCheck := ReadinessCheck{ID: "configuration", Label: "Instance configuration", Action: "configuration"}
	var inspection instanceconfig.ManifestInspection
	var inspectionErr error
	if state.missing || inspectManifest {
		inspection, inspectionErr = m.instanceIO.InspectManifest()
		if inspectionErr != nil {
			result.Initialization.ManifestInspectError = "Rootlet could not inspect the optional instance.toml."
		} else if inspection.Exists {
			result.Initialization.ManifestExists = true
			result.Initialization.ManifestValid = inspection.Valid
			result.Initialization.ManifestDiagnostics = inspection.Diagnostics
		}
	}
	if state.missing {
		if inspectionErr != nil {
			configurationCheck.State = "blocked"
			configurationCheck.Detail = "Rootlet could not inspect the optional instance.toml."
		} else if inspection.Exists {
			result.Initialization.State = "manifest-detected"
			result.Initialization.ManifestExists = true
			result.Initialization.ManifestValid = inspection.Valid
			result.Initialization.ManifestDiagnostics = inspection.Diagnostics
			configurationCheck.State = "pending"
			configurationCheck.Detail = "An optional instance.toml was detected. Confirm whether to import it."
			configurationCheck.Action = "bootstrap"
			if !inspection.Valid {
				configurationCheck.State = "blocked"
				configurationCheck.Detail = "The detected instance.toml is invalid. Review it or use guided setup."
			}
		} else {
			configurationCheck.State = "missing"
			configurationCheck.Detail = "Choose a game and launch method to initialize this Instance."
			configurationCheck.Action = "bootstrap"
		}
		result.Readiness = append(result.Readiness, configurationCheck)
		return result
	}
	if state.configError != nil {
		result.Initialization.State = "local-error"
		result.Configuration.State = ConfigurationError
		result.Configuration.Diagnostics = append([]rootletinstance.Diagnostic{}, state.configErrors...)
		configurationCheck.Action = "configuration"
		configurationCheck.State = "blocked"
		configurationCheck.Detail = state.configError.Error()
		result.Readiness = append(result.Readiness, configurationCheck)
		return result
	}
	definition := state.document.Definition
	result.PreparationPlan = m.buildPreparationPlan(context.Background(), state.document)
	result.Initialization.State = "ready"
	result.Deployment.Mode = definition.Setup.Mode
	if state.services.DefinitionView != nil {
		identity := state.services.DefinitionView.Identity(definition)
		result.Deployment.Platform, result.Deployment.Version = identity.Platform, identity.Version
	}
	if definition.Setup.Mode == rootletinstance.SetupManaged && state.document.Local.Setup.Managed != nil {
		managed := state.document.Local.Setup.Managed
		result.Deployment.State = "pending"
		if managed.Completed {
			result.Deployment.State = "ready"
		}
		if managed.InstallerInput.ProviderArtifact != nil {
			artifact := managed.InstallerInput.ProviderArtifact
			result.Deployment.Artifact = &DeploymentArtifactSummary{ID: artifact.ID, Algorithm: artifact.Integrity.Algorithm, Digest: artifact.Integrity.Value}
		}
		if managed.GeneratedLaunch != nil {
			result.Deployment.GeneratedMode = managed.GeneratedLaunch.Mode
		}
		if preparationError := m.currentPreparationError(); preparationError != "" {
			result.Deployment.State = "failed"
			result.Deployment.PreparationError = preparationError
		}
	} else {
		result.Deployment.State = "ready"
	}
	result.Configuration.State = ConfigurationValid
	result.Configuration.Exists = true
	result.Name = firstNonEmpty(valueOfString(definition.Name), result.Name)
	result.Driver.ID = firstNonEmpty(definition.Kind, definition.Process.Family)
	if state.gameActive {
		result.Driver.Label = state.services.Label
	} else {
		result.Driver.Label = "Generic Process"
	}
	configurationCheck.State = "ready"
	configurationCheck.Detail = instanceconfig.FileName + " is valid."
	configurationCheck.Action = "configuration"
	result.Readiness = append(result.Readiness, configurationCheck)
	result.Driver.Capabilities = []string{"console", "lifecycle"}
	if state.gameActive {
		result.Driver.Capabilities = append([]string{"configuration"}, result.Driver.Capabilities...)
	}
	if state.gameActive {
		result.Readiness = append(result.Readiness, state.services.Launch.Inspect().Requirements...)
	}
	setupCheck := ReadinessCheck{ID: "setup", Label: "Instance setup"}
	switch definition.Setup.Mode {
	case rootletinstance.SetupExternal:
		setupCheck.State = "ready"
		setupCheck.Detail = "External setup requires no Rootlet preparation."
	case rootletinstance.SetupHook:
		if state.document.Local.Setup.Hook != nil && state.document.Local.Setup.Hook.CompletedFingerprint != nil && *state.document.Local.Setup.Hook.CompletedFingerprint == state.document.Local.Setup.Hook.Fingerprint {
			setupCheck.State = "ready"
			setupCheck.Detail = "Hook setup is complete."
		} else {
			setupCheck.State = "pending"
			setupCheck.Detail = "Prepare the adopted Hook before launch."
			setupCheck.Action = "prepare"
		}
	case rootletinstance.SetupManaged:
		if state.document.Local.Setup.Managed != nil && state.document.Local.Setup.Managed.Completed {
			setupCheck.State = "ready"
			setupCheck.Detail = "Managed setup is complete."
			if result.Deployment.Artifact != nil {
				setupCheck.Detail = fmt.Sprintf("Managed setup is complete. The provider artifact is locked and verified with %s.", strings.ToUpper(result.Deployment.Artifact.Algorithm))
			}
		} else {
			setupCheck.State = "pending"
			setupCheck.Detail = "Prepare the managed server artifact before launch."
			setupCheck.Action = "prepare"
		}
	}
	if result.Deployment.PreparationError != "" {
		setupCheck.State = "blocked"
		setupCheck.Detail = result.Deployment.PreparationError
		setupCheck.Action = "prepare"
	}
	result.Readiness = append(result.Readiness, setupCheck)
	if state.launchError != nil {
		result.Launch = state.launch
		if definition.Setup.Mode == rootletinstance.SetupManaged && (state.document.Local.Setup.Managed == nil || !state.document.Local.Setup.Managed.Completed) {
			result.Configured = true
			result.Readiness = append(result.Readiness, ReadinessCheck{ID: "launch", State: "pending", Label: "Launch command", Detail: "The managed launch command will be generated during preparation."})
			return result
		}
		result.Launch.Error = state.launchError.Error()
		result.Readiness = append(result.Readiness, ReadinessCheck{ID: "launch", State: "blocked", Label: "Launch command", Detail: state.launchError.Error(), Action: "configuration"})
		return result
	}

	result.Configured = true
	result.Launch = state.launch
	result.Readiness = append(result.Readiness,
		ReadinessCheck{ID: "launch", State: "ready", Label: "Launch command", Detail: state.target + " is available.", Action: "configuration"},
	)
	if !state.gameActive {
		return result
	}

	gameInspection := state.services.Launch.Inspect()
	result.Readiness = append(result.Readiness, gameInspection.Readiness...)

	if state.launch.InitialMemory != "" || state.launch.MaximumMemory != "" {
		result.Facts = append(result.Facts, InstanceFact{Key: "RAM", Value: state.launch.InitialMemory + " / " + state.launch.MaximumMemory})
	}
	result.Facts = append(result.Facts, gameInspection.Facts...)
	return result
}

func (m *Manager) loadInstanceState(ctx context.Context) instanceState {
	adopted, err := m.instanceIO.EnsureAdopted()
	if errors.Is(err, instanceconfig.ErrManifestNotFound) || errors.Is(err, instanceconfig.ErrNotFound) {
		return instanceState{missing: true, configuration: adopted.State}
	}
	if err != nil {
		state := instanceState{configuration: adopted.State, configError: err}
		var invalidLocal *instanceconfig.InvalidDocumentError
		var unsupported *instanceconfig.UnsupportedVersionError
		var invalidManifest *instanceconfig.InvalidManifestError
		switch {
		case errors.As(err, &invalidLocal), errors.As(err, &unsupported):
			state.configErrors = []rootletinstance.Diagnostic{{Severity: rootletinstance.SeverityError, Code: "invalid-local-configuration", Path: m.instanceStore.Path(), Message: err.Error()}}
		case errors.As(err, &invalidManifest):
			state.configErrors = append([]rootletinstance.Diagnostic{}, invalidManifest.Diagnostics...)
		default:
			state.configErrors = []rootletinstance.Diagnostic{{Severity: rootletinstance.SeverityError, Code: "adoption-operation-error", Path: filepath.Join(m.root, "instance.toml"), Message: err.Error()}}
		}
		return state
	}
	document, configuration := adopted.Document, adopted.State
	services, serviceErr := m.servicesFor(document.Definition.Kind)
	if serviceErr != nil {
		return instanceState{document: document, configuration: configuration, configError: serviceErr, configErrors: []rootletinstance.Diagnostic{{Severity: rootletinstance.SeverityError, Code: "unsupported-kind", Path: "kind", Message: "The configured provider is unavailable."}}}
	}
	process := document.Definition.Process
	state := instanceState{
		document:      document,
		configuration: configuration,
		stopPolicy:    process.Stop,
		gameActive:    services.Kind != "" && services.Launch != nil,
		services:      services,
		launch: LaunchSummary{
			Type:            process.Family,
			JVMArgs:         []string{},
			ServerArgs:      processArgs(process),
			ResolvedCommand: []string{},
			Warnings:        []string{},
		},
	}
	if process.Java != nil {
		if document.Definition.Setup.Mode == rootletinstance.SetupManaged {
			state.launch.Type = "managed"
		} else {
			state.launch.Type = process.Java.Mode
		}
		state.launch.JVMArgs = append([]string{}, process.Java.JVMArgs...)
		state.launch.InitialMemory = valueOfString(process.Java.InitialHeap)
		state.launch.MaximumMemory = valueOfString(process.Java.MaximumHeap)
		if process.Java.MinimumVersion != nil {
			state.launch.JavaVersion = *process.Java.MinimumVersion
		}
		if services.Launch != nil {
			if providerMajor, err := services.Launch.JavaMajor(document.Definition, document.Local); err == nil && providerMajor != nil && state.launch.JavaVersion < *providerMajor {
				state.launch.JavaVersion = *providerMajor
			}
		}
		if document.Local.Java != nil {
			state.launch.JavaRuntimeSelection = document.Local.Java.Runtime
			state.launch.JavaRuntime = document.Local.Java.Runtime
		}
	}
	resolved, err := ResolveLaunch(ctx, m.root, document.Definition, document.Local, runtime.GOOS, m.localJavaRuntimeInventory(), services.Launch)
	if err != nil {
		state.launchError = err
		return state
	}
	state.spec = resolved.Spec
	state.target = resolved.Target
	state.launch.Ready = true
	state.launch.Target = resolved.Target
	state.launch.Warnings = append([]string{}, resolved.Warnings...)
	state.launch.ResolvedCommand = append([]string{resolved.Spec.Command}, resolved.Spec.Args...)
	if resolved.Java != nil {
		state.launch.Java = resolved.Spec.Command
		state.launch.JavaRuntime = resolved.Java.ID
		state.launch.JavaSource = resolved.Java.Source
		state.launch.JavaVendor = resolved.Java.Vendor
		state.launch.JavaRuntimeVersion = resolved.Java.Version
	}
	return state
}

func processArgs(process rootletinstance.Process) []string {
	switch process.Family {
	case rootletinstance.FamilyJava:
		return append([]string{}, process.Java.Args...)
	case rootletinstance.FamilyScript:
		return append([]string{}, process.Script.Args...)
	case rootletinstance.FamilyExec:
		return append([]string{}, process.Exec.Args...)
	default:
		return []string{}
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func stringPointerIfSet(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return append([]string{}, values...)
}
