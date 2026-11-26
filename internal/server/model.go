package server

import (
	"bytes"
	"encoding/json"
	"fmt"
)

const (
	FamilyJava   = "java"
	FamilyScript = "script"
	FamilyExec   = "exec"

	SetupManaged  = "managed"
	SetupHook     = "hook"
	SetupExternal = "external"

	JavaModeJar     = "jar"
	JavaModeArgfile = "argfile"

	SeverityError   = "error"
	SeverityWarning = "warning"

	DiagnosticSyntaxError              = "syntax-error"
	DiagnosticUnsupportedSchemaVersion = "unsupported-schema-version"
	DiagnosticMissingField             = "missing-field"
	DiagnosticInvalidFieldType         = "invalid-field-type"
	DiagnosticInvalidValue             = "invalid-value"
	DiagnosticInvalidPath              = "invalid-path"
	DiagnosticMissingProcessFamily     = "missing-process-family"
	DiagnosticMultipleProcessFamilies  = "multiple-process-families"
	DiagnosticInactiveField            = "inactive-field"
	DiagnosticInactiveTable            = "inactive-table"
	DiagnosticConflictingFields        = "conflicting-fields"
	DiagnosticUnknownField             = "unknown-field"
	DiagnosticUnsupportedCombination   = "unsupported-combination"
)

type Definition struct {
	Name    *string         `json:"name"`
	Kind    string          `json:"kind"`
	Config  json.RawMessage `json:"config"`
	Setup   Setup           `json:"setup"`
	Process Process         `json:"process"`
}

// LaunchSpec is a resolved command. Validating and owning its execution belongs
// to the process layer, not the wire representation of the server definition.
type LaunchSpec struct {
	Command string
	Args    []string
	Dir     string
}

type ReadinessCheck struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Label    string `json:"label"`
	Detail   string `json:"detail,omitempty"`
	Action   string `json:"action,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

type InstanceFact struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type PreparationPlanStep struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Detail   string `json:"detail"`
	Decision string `json:"decision"`
}

type Setup struct {
	Mode     string         `json:"mode"`
	Managed  *ManagedSetup  `json:"managed,omitempty"`
	Hook     *HookSetup     `json:"hook,omitempty"`
	External *ExternalSetup `json:"external,omitempty"`
}

type ManagedSetup struct {
	Installer *string `json:"installer"`
}

type HookSetup struct {
	Unix           *string  `json:"unix"`
	Windows        *string  `json:"windows"`
	Args           []string `json:"args"`
	TimeoutSeconds int      `json:"timeoutSeconds"`
}

type ExternalSetup struct{}

type Process struct {
	Family string         `json:"family"`
	Java   *JavaProcess   `json:"java,omitempty"`
	Script *ScriptProcess `json:"script,omitempty"`
	Exec   *ExecProcess   `json:"exec,omitempty"`
	Stop   StopPolicy     `json:"stop"`
}

type JavaProcess struct {
	Mode            string   `json:"mode,omitempty"`
	MinimumVersion  *int     `json:"minimumVersion"`
	InitialHeap     *string  `json:"initialHeap"`
	MaximumHeap     *string  `json:"maximumHeap"`
	JVMArgs         []string `json:"jvmArgs"`
	Jar             *string  `json:"jar,omitempty"`
	UnixArgsFile    *string  `json:"unixArgsFile,omitempty"`
	WindowsArgsFile *string  `json:"windowsArgsFile,omitempty"`
	Args            []string `json:"args"`
}

func (p JavaProcess) MarshalJSON() ([]byte, error) {
	if p.Mode == "" {
		return json.Marshal(struct {
			MinimumVersion *int     `json:"minimumVersion"`
			InitialHeap    *string  `json:"initialHeap"`
			MaximumHeap    *string  `json:"maximumHeap"`
			JVMArgs        []string `json:"jvmArgs"`
			Args           []string `json:"args"`
		}{p.MinimumVersion, p.InitialHeap, p.MaximumHeap, p.JVMArgs, p.Args})
	}
	return json.Marshal(struct {
		Mode            string   `json:"mode"`
		MinimumVersion  *int     `json:"minimumVersion"`
		InitialHeap     *string  `json:"initialHeap"`
		MaximumHeap     *string  `json:"maximumHeap"`
		JVMArgs         []string `json:"jvmArgs"`
		Jar             *string  `json:"jar"`
		UnixArgsFile    *string  `json:"unixArgsFile"`
		WindowsArgsFile *string  `json:"windowsArgsFile"`
		Args            []string `json:"args"`
	}{p.Mode, p.MinimumVersion, p.InitialHeap, p.MaximumHeap, p.JVMArgs, p.Jar, p.UnixArgsFile, p.WindowsArgsFile, p.Args})
}

func (p *JavaProcess) UnmarshalJSON(data []byte) error {
	var value struct {
		Mode            string   `json:"mode"`
		MinimumVersion  *int     `json:"minimumVersion"`
		InitialHeap     *string  `json:"initialHeap"`
		MaximumHeap     *string  `json:"maximumHeap"`
		JVMArgs         []string `json:"jvmArgs"`
		Jar             *string  `json:"jar"`
		UnixArgsFile    *string  `json:"unixArgsFile"`
		WindowsArgsFile *string  `json:"windowsArgsFile"`
		Args            []string `json:"args"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return fmt.Errorf("parse Java process: %w", err)
	}
	*p = JavaProcess{
		Mode: value.Mode, MinimumVersion: value.MinimumVersion, InitialHeap: value.InitialHeap,
		MaximumHeap: value.MaximumHeap, JVMArgs: value.JVMArgs, Jar: value.Jar,
		UnixArgsFile: value.UnixArgsFile, WindowsArgsFile: value.WindowsArgsFile, Args: value.Args,
	}
	return nil
}

type ScriptProcess struct {
	Unix    *string  `json:"unix"`
	Windows *string  `json:"windows"`
	Args    []string `json:"args"`
}

type ExecProcess struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type StopPolicy struct {
	Method         string  `json:"method"`
	Command        *string `json:"command"`
	TimeoutSeconds *int    `json:"timeoutSeconds"`
}

type LocalState struct {
	IdentityLocked bool            `json:"identityLocked"`
	Java           *JavaLocalState `json:"java"`
	Setup          LocalSetup      `json:"setup"`
	ProviderState  json.RawMessage `json:"providerState"`
}

// Setup attempts and actual execution are durable boundaries, not creation.
// Existing preparation authority is conservatively treated as used as well.
func (l LocalState) IdentityInUse() bool {
	if l.IdentityLocked {
		return true
	}
	if m := l.Setup.Managed; m != nil && (m.Completed || m.GeneratedLaunch != nil || m.InstallerInput.ProviderArtifact != nil) {
		return true
	}
	return l.Setup.Hook != nil && l.Setup.Hook.CompletedFingerprint != nil
}

type JavaLocalState struct {
	_       struct{} `nullable:"true"`
	Runtime string   `json:"runtime"`
}

type LocalSetup struct {
	Mode     string              `json:"mode"`
	Managed  *ManagedLocalState  `json:"managed,omitempty"`
	Hook     *HookLocalState     `json:"hook,omitempty"`
	External *ExternalLocalState `json:"external,omitempty"`
}

type ManagedLocalState struct {
	InstallerInput  InstallerInput   `json:"installerInput"`
	GeneratedLaunch *GeneratedLaunch `json:"generatedLaunch"`
	Completed       bool             `json:"completed"`
}

type InstallerInput struct {
	Source           string            `json:"source"`
	Path             *string           `json:"path"`
	SHA256           *string           `json:"sha256"`
	ProviderArtifact *ProviderArtifact `json:"providerArtifact"`
}

type ProviderArtifact struct {
	_         struct{}  `nullable:"true"`
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	Integrity Integrity `json:"integrity"`
}

type Integrity struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

type GeneratedLaunch struct {
	_               struct{} `nullable:"true"`
	Mode            string   `json:"mode"`
	Jar             *string  `json:"jar"`
	UnixArgsFile    *string  `json:"unixArgsFile"`
	WindowsArgsFile *string  `json:"windowsArgsFile"`
}

type HookLocalState struct {
	Fingerprint          string  `json:"fingerprint"`
	UnixSHA256           *string `json:"unixSha256"`
	WindowsSHA256        *string `json:"windowsSha256"`
	CompletedFingerprint *string `json:"completedFingerprint"`
}

type ExternalLocalState struct{}

type Diagnostic struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Path     string `json:"path"`
	Message  string `json:"message"`
}

func (d Diagnostic) IsError() bool {
	return d.Severity == SeverityError
}
