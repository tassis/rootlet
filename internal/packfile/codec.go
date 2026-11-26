package packfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/BurntSushi/toml"
	"github.com/tassis/rootlet/internal/server"
)

type DecodeResult struct {
	Definition  *server.ProviderDefinition
	Diagnostics []server.Diagnostic
}

type commonDocument struct {
	SchemaVersion *int        `toml:"schema_version"`
	Kind          *string     `toml:"kind"`
	Name          *string     `toml:"name"`
	Setup         *rawSetup   `toml:"setup"`
	Process       *rawProcess `toml:"process"`
}

// Decode selects a codec by kind without knowing the selected table's fields.
// The caller retains source bytes as the adoption/revision authority.
func Decode(source []byte, lookup server.CodecLookup) DecodeResult {
	result := DecodeResult{Diagnostics: []server.Diagnostic{}}
	var raw commonDocument
	metadata, err := toml.Decode(string(source), &raw)
	if err != nil {
		result.Diagnostics = append(result.Diagnostics, syntaxDiagnostic(err))
		return result
	}
	if raw.SchemaVersion == nil || *raw.SchemaVersion != InstanceSchemaVersion {
		result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticUnsupportedSchemaVersion, "schema_version", "Unsupported or missing schema_version."))
	}
	if raw.Kind == nil || !kindPattern.MatchString(valueOrZero(raw.Kind)) {
		result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticInvalidValue, "kind", "A valid kind is required."))
		return result
	}
	kind := *raw.Kind
	for _, reserved := range []string{"schema_version", "kind", "name", "setup", "process"} {
		if kind == reserved {
			result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticInvalidValue, "kind", "Kind conflicts with a common root field."))
			return result
		}
	}
	var codec server.KindCodec
	var supported bool
	if lookup != nil {
		codec, supported = lookup(kind)
	}
	if !supported || codec == nil {
		result.Diagnostics = append(result.Diagnostics, errorDiagnostic("unsupported-kind", "kind", "The selected provider is not supported."))
		return result
	}
	for _, key := range metadata.Undecoded() {
		if len(key) > 0 && key[0] == kind {
			continue
		}
		result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticUnknownField, key.String(), "Unknown common field or unselected provider table."))
	}
	var document map[string]any
	if _, err := toml.Decode(string(source), &document); err != nil {
		result.Diagnostics = append(result.Diagnostics, syntaxDiagnostic(err))
		return result
	}
	if table, present := document[kind]; present {
		if _, ok := table.(map[string]any); !ok {
			result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticInvalidFieldType, kind, "Provider configuration must be a table."))
		}
	}
	if raw.Setup == nil || raw.Process == nil {
		result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticMissingField, "$", "Setup and process are required."))
		return result
	}
	result.Diagnostics = append(result.Diagnostics, validateRawSetup(raw.Setup)...)
	families := 0
	if raw.Process.Java != nil {
		families++
		if raw.Process.Java.JVMArgs == nil || raw.Process.Java.Args == nil {
			result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticMissingField, "process.java", "Java argument arrays are required."))
		}
	}
	if raw.Process.Script != nil {
		families++
		if raw.Process.Script.Args == nil {
			result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticMissingField, "process.script.args", "Script args are required."))
		}
	}
	if raw.Process.Exec != nil {
		families++
		if raw.Process.Exec.Args == nil {
			result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticMissingField, "process.exec.args", "Executable args are required."))
		}
	}
	if families != 1 {
		result.Diagnostics = append(result.Diagnostics, errorDiagnostic(server.DiagnosticMultipleProcessFamilies, "process", "Exactly one process family is required."))
	}
	if hasDiagnosticErrors(result.Diagnostics) {
		sortDiagnostics(result.Diagnostics)
		return result
	}
	common := server.DefinitionEnvelope{Kind: kind, Name: copyPointer(raw.Name), Setup: normalizeSetup(raw.Setup), Process: normalizeProcessFields(raw.Process)}
	declared := []string{}
	for _, key := range metadata.Keys() {
		declared = append(declared, key.String())
	}
	var config json.RawMessage
	if selected, exists := document[kind]; exists {
		config, _ = json.Marshal(selected)
	}
	input, err := server.NewDefinitionSnapshot(server.ProviderDefinition{DefinitionEnvelope: common, Config: config}, declared)
	if err != nil {
		result.Diagnostics = append(result.Diagnostics, errorDiagnostic("invalid-definition", "$", "Cannot snapshot definition."))
		return result
	}
	normalized, diagnostics := codec.DecodePortable(string(source), input)
	result.Diagnostics = append(result.Diagnostics, diagnostics...)
	// Currently the only common provider default is an omitted stop policy.
	// Explicit common input and kind cannot be replaced by a codec.
	expected := common
	if !input.Declared("process.stop") {
		expected.Process.Stop = normalized.Process.Stop
	}
	if !reflect.DeepEqual(expected, normalized.DefinitionEnvelope) {
		result.Diagnostics = append(result.Diagnostics, errorDiagnostic("invalid-provider-result", "$", "Provider changed explicit common configuration."))
	}
	result.Diagnostics = append(result.Diagnostics, server.ValidateEnvelope(normalized.DefinitionEnvelope)...)
	sortDiagnostics(result.Diagnostics)
	if !hasDiagnosticErrors(result.Diagnostics) {
		result.Definition = &normalized
	}
	return result
}

// Encode emits shared configuration and the codec's same-kind table. It never
// accepts provider local state or writes files itself.
func Encode(definition server.ProviderDefinition, lookup server.CodecLookup) ([]byte, error) {
	if lookup == nil {
		return nil, errors.New("provider lookup is required")
	}
	codec, supported := lookup(definition.Kind)
	if !supported || codec == nil {
		return nil, errors.New("unsupported provider kind")
	}
	input, err := server.NewDefinitionSnapshot(definition, []string{"process.stop"})
	if err != nil {
		return nil, err
	}
	normalized, diagnostics := codec.Normalize(input)
	if !reflect.DeepEqual(normalized.DefinitionEnvelope, definition.DefinitionEnvelope) {
		diagnostics = append(diagnostics, errorDiagnostic("invalid-provider-result", "$", "Provider changed explicit common configuration."))
	}
	diagnostics = append(diagnostics, server.ValidateEnvelope(normalized.DefinitionEnvelope)...)
	if hasDiagnosticErrors(diagnostics) {
		return nil, &InstanceValidationError{Diagnostics: diagnostics}
	}
	common := struct {
		SchemaVersion int             `toml:"schema_version"`
		Kind          string          `toml:"kind"`
		Name          *string         `toml:"name,omitempty"`
		Setup         writableSetup   `toml:"setup"`
		Process       writableProcess `toml:"process"`
	}{InstanceSchemaVersion, normalized.Kind, normalized.Name, writableSetupFrom(normalized.Setup), writableProcessFrom(normalized.Process)}
	var output bytes.Buffer
	if err := toml.NewEncoder(&output).Encode(common); err != nil {
		return nil, err
	}
	normalizedInput, err := server.NewDefinitionSnapshot(normalized, []string{"process.stop"})
	if err != nil {
		return nil, err
	}
	section, err := codec.EncodePortable(normalizedInput)
	if err != nil {
		return nil, err
	}
	// A codec cannot inject another root key, including common declarations.
	var tables map[string]any
	if _, err := toml.Decode(string(section), &tables); err != nil {
		return nil, err
	}
	for key := range tables {
		if key != normalized.Kind {
			return nil, errors.New("provider export contained an unselected root key")
		}
	}
	output.WriteByte('\n')
	output.Write(section)
	decoded := Decode(output.Bytes(), lookup)
	if decoded.Definition == nil {
		return nil, &InstanceValidationError{Diagnostics: decoded.Diagnostics}
	}
	if !reflect.DeepEqual(decoded.Definition.DefinitionEnvelope, normalized.DefinitionEnvelope) || !bytes.Equal(decoded.Definition.Config, normalized.Config) {
		return nil, errors.New("provider export changed the normalized definition")
	}
	return output.Bytes(), nil
}
