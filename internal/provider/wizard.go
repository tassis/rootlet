package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"regexp"

	"github.com/tassis/rootlet/internal/server"
)

// OnboardingDraft is client-owned input and may be incomplete. It deliberately
// excludes private provider state, step indices and navigation history.
type OnboardingDraft struct {
	Kind      string          `json:"kind"`
	Name      *string         `json:"name,omitempty"`
	Setup     *server.Setup   `json:"setup,omitempty"`
	Process   *server.Process `json:"process,omitempty"`
	RuntimeID string          `json:"runtimeId,omitempty"`
	Config    json.RawMessage `json:"config,omitempty"`
	// Decoder provenance, not a writable field in the request body.
	StopDeclared bool `json:"-"`
}

func (d *OnboardingDraft) UnmarshalJSON(data []byte) error {
	type plain OnboardingDraft
	var value plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	var source struct {
		Process map[string]json.RawMessage `json:"process"`
	}
	if err := json.Unmarshal(data, &source); err != nil {
		return err
	}
	_, value.StopDeclared = source.Process["stop"]
	*d = OnboardingDraft(value)
	return nil
}

func (d OnboardingDraft) DefinitionInput() (server.DefinitionSnapshot, error) {
	if d.Setup == nil || d.Process == nil {
		return server.DefinitionSnapshot{}, &server.Problem{Category: server.ProblemInvalid, Code: "missing-parameters", Message: "Setup and process parameters are required."}
	}
	declared := []string{}
	if d.StopDeclared || d.Process.Stop.Method != "" {
		declared = append(declared, "process.stop")
	}
	return server.NewDefinitionSnapshot(server.ProviderDefinition{DefinitionEnvelope: server.DefinitionEnvelope{Kind: d.Kind, Name: d.Name, Setup: *d.Setup, Process: *d.Process}, Config: d.Config}, declared)
}

var runtimeSelectionPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*:[A-Za-z0-9._-]+$`)

func RuntimeDiagnostics(d OnboardingDraft) []server.Diagnostic {
	diagnostics := []server.Diagnostic{}
	if d.RuntimeID != "" && d.RuntimeID != "auto" && !runtimeSelectionPattern.MatchString(d.RuntimeID) {
		diagnostics = append(diagnostics, server.Diagnostic{Severity: server.SeverityError, Code: server.DiagnosticInvalidValue, Path: "runtimeId", Message: "Select auto or a runtime inventory ID."})
	}
	if d.Process != nil && d.Process.Family != server.FamilyJava && d.RuntimeID != "" {
		diagnostics = append(diagnostics, server.Diagnostic{Severity: server.SeverityError, Code: server.DiagnosticInactiveField, Path: "runtimeId", Message: "This process family does not use a Java runtime selection."})
	}
	return diagnostics
}

func (d OnboardingDraft) CommonDiagnostics(normalized server.ProviderDefinition) []server.Diagnostic {
	diagnostics := server.ValidateEnvelope(normalized.DefinitionEnvelope)
	if d.Setup == nil || d.Process == nil {
		return diagnostics
	}
	expected := server.DefinitionEnvelope{Kind: d.Kind, Name: d.Name, Setup: *d.Setup, Process: *d.Process}
	if !d.StopDeclared && d.Process.Stop.Method == "" {
		expected.Process.Stop = normalized.Process.Stop
	}
	if !reflect.DeepEqual(expected, normalized.DefinitionEnvelope) {
		diagnostics = append(diagnostics, server.Diagnostic{Severity: server.SeverityError, Code: server.DiagnosticInvalidValue, Path: "process", Message: "Explicit common parameters cannot be replaced or discarded."})
	}
	return diagnostics
}

type FieldType string

const (
	FieldText    FieldType = "text"
	FieldSelect  FieldType = "select"
	FieldNumber  FieldType = "number"
	FieldBoolean FieldType = "boolean"
	FieldArgv    FieldType = "argv"
)

type Option struct {
	Value json.RawMessage `json:"value"`
	Label string          `json:"label"`
}

type OptionsStatus string

const (
	OptionsReady       OptionsStatus = "ready"
	OptionsNeedsInput  OptionsStatus = "needs-input"
	OptionsUnavailable OptionsStatus = "unavailable"
)

// Field describes data, not an executable component or a workflow instruction.
// SuggestedValue is distinct from user input; describe cannot silently replace
// a selected exact version or other explicitly supplied value.
type Field struct {
	Key            string          `json:"key"`
	Label          string          `json:"label"`
	Type           FieldType       `json:"type"`
	Required       bool            `json:"required"`
	SuggestedValue json.RawMessage `json:"suggestedValue,omitempty"`
	Options        []Option        `json:"options,omitempty"`
	OptionsStatus  OptionsStatus   `json:"optionsStatus,omitempty"`
	Needs          []string        `json:"needs,omitempty"`
}

type FieldGroup struct {
	ID     string  `json:"id"`
	Label  string  `json:"label"`
	Fields []Field `json:"fields"`
}

type CatalogState string

const (
	CatalogFresh       CatalogState = "fresh"
	CatalogStale       CatalogState = "stale"
	CatalogUnavailable CatalogState = "unavailable"
)

// CatalogStatus describes the snapshot used for the returned options. Revision
// is neither a submission authorization nor a substitute for provider validation.
type CatalogStatus struct {
	State    CatalogState `json:"state"`
	Revision string       `json:"revision,omitempty"`
	Message  string       `json:"message,omitempty"`
}

type OnboardingDescription struct {
	Groups            []FieldGroup        `json:"groups"`
	MissingParameters []string            `json:"missingParameters"`
	Diagnostics       []server.Diagnostic `json:"diagnostics"`
	CanSubmit         bool                `json:"canSubmit"`
	Catalog           *CatalogStatus      `json:"catalog,omitempty"`
}

// Wizard describes whichever parameters are currently available, regardless of
// filling order. It may inspect root/catalog data, but must not adopt, install,
// execute setup commands or start a server. Submission revalidates independently.
type Wizard interface {
	Describe(context.Context, OnboardingDraft) (OnboardingDescription, error)
}

// DeclarationWizard supplies editing fields without consulting a recommendation
// catalog. Imported definitions are validated by the codec, like portable input.
type DeclarationWizard interface {
	DescribeDeclaration(context.Context, OnboardingDraft) (OnboardingDescription, error)
}

// WizardLookup is independent of the currently initialized operational provider.
// It serves requested kinds before local authority exists, without replacing
// the manager's launch/preparation/console service selection.
type WizardLookup func(kind string) (Wizard, bool)
