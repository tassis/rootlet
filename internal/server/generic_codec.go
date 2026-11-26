package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
)

// GenericCodec handles process-only definitions, not a fallback for unknown games.
// AllowManaged is used by explicitly registered acquisition implementations.
type GenericCodec struct{ AllowManaged bool }

func GenericCodecs(kind string) (KindCodec, bool) {
	return &GenericCodec{}, kind == "generic-server" || kind == "generic-java"
}

func (c *GenericCodec) Normalize(input DefinitionSnapshot) (ProviderDefinition, []Diagnostic) {
	definition, err := input.Decode()
	diagnostics := []Diagnostic{}
	invalid := func(path, message string) {
		diagnostics = append(diagnostics, Diagnostic{Severity: SeverityError, Code: DiagnosticInvalidValue, Path: path, Message: message})
	}
	if err != nil {
		invalid("$", "Invalid definition.")
		return definition, diagnostics
	}
	if len(definition.Config) > 0 && !bytes.Equal(bytes.TrimSpace(definition.Config), []byte("null")) {
		var value map[string]json.RawMessage
		if err := json.Unmarshal(definition.Config, &value); err != nil || len(value) != 0 || value == nil {
			invalid("config", "Process-only configuration must be an empty object.")
		}
	}
	if !c.AllowManaged && definition.Setup.Mode == SetupManaged {
		invalid("setup.mode", "No managed preparation implementation is registered.")
	}
	definition.Config = json.RawMessage(`{}`)
	return definition, diagnostics
}

func (c *GenericCodec) DecodePortable(_ string, input DefinitionSnapshot) (ProviderDefinition, []Diagnostic) {
	return c.Normalize(input)
}
func (c *GenericCodec) EncodePortable(input DefinitionSnapshot) ([]byte, error) {
	_, diagnostics := c.Normalize(input)
	if len(diagnostics) > 0 {
		return nil, errors.New("invalid process-only definition")
	}
	return nil, nil
}

func (c *GenericCodec) ValidateUpdate(current, next DefinitionSnapshot) error {
	before, oldErrors := c.Normalize(current)
	after, newErrors := c.Normalize(next)
	if len(oldErrors) > 0 || len(newErrors) > 0 {
		return errors.New("invalid process-only configuration")
	}
	if before.Kind != after.Kind || !reflect.DeepEqual(before.Setup, after.Setup) || before.Process.Family != after.Process.Family {
		return ErrIdentityImmutable
	}
	return nil
}

func (c *GenericCodec) AdoptionInputs(input DefinitionSnapshot) ([]AdoptionInput, error) {
	definition, err := input.Decode()
	if err != nil {
		return nil, err
	}
	if definition.Setup.Mode == SetupManaged && definition.Setup.Managed != nil && definition.Setup.Managed.Installer != nil {
		return []AdoptionInput{{Path: *definition.Setup.Managed.Installer}}, nil
	}
	return nil, nil
}

func (c *GenericCodec) InitializeLocal(input DefinitionSnapshot, inputs []VerifiedInput) (ProviderLocalState, error) {
	definition, diagnostics := c.Normalize(input)
	if len(diagnostics) > 0 {
		return ProviderLocalState{}, errors.New("invalid process-only configuration")
	}
	state := ProviderLocalState{}
	if definition.Setup.Mode == SetupManaged {
		state.Managed = &ManagedLocalState{InstallerInput: InstallerInput{Source: "provider"}}
		if definition.Setup.Managed != nil && definition.Setup.Managed.Installer != nil {
			path := *definition.Setup.Managed.Installer
			for _, verified := range inputs {
				if verified.Path == path {
					digest := verified.SHA256
					state.Managed.InstallerInput = InstallerInput{Source: "bundled", Path: &path, SHA256: &digest}
				}
			}
			if state.Managed.InstallerInput.Source != "bundled" {
				return ProviderLocalState{}, errors.New("verified adoption input is required")
			}
		}
	}
	return state, nil
}

func (c *GenericCodec) ValidateLocal(input DefinitionSnapshot, raw string) error {
	definition, diagnostics := c.Normalize(input)
	if len(diagnostics) > 0 {
		return errors.New("invalid process-only configuration")
	}
	var local ProviderLocalState
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&local); err != nil {
		return err
	}
	if len(local.Data) > 0 && !bytes.Equal(bytes.TrimSpace(local.Data), []byte("null")) && !bytes.Equal(bytes.TrimSpace(local.Data), []byte("{}")) {
		return errors.New("unknown process-only private state")
	}
	if definition.Setup.Mode != SetupManaged {
		if local.Managed != nil {
			return errors.New("inactive managed authority")
		}
		return nil
	}
	if local.Managed == nil {
		return errors.New("managed authority required")
	}
	return nil
}

func (c *GenericCodec) ValidateTransition(input DefinitionSnapshot, current, next string) error {
	if err := c.ValidateLocal(input, current); err != nil {
		return err
	}
	if err := c.ValidateLocal(input, next); err != nil {
		return err
	}
	var before, after ProviderLocalState
	if err := json.Unmarshal([]byte(current), &before); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(next), &after); err != nil {
		return err
	}
	if before.Managed == nil {
		if after.Managed != nil {
			return ErrIdentityImmutable
		}
		return nil
	}
	a, b := before.Managed, after.Managed
	if b == nil || a.InstallerInput.Source != b.InstallerInput.Source || !reflect.DeepEqual(a.InstallerInput.Path, b.InstallerInput.Path) || !reflect.DeepEqual(a.InstallerInput.SHA256, b.InstallerInput.SHA256) {
		return ErrIdentityImmutable
	}
	if a.InstallerInput.ProviderArtifact != nil && !reflect.DeepEqual(a.InstallerInput.ProviderArtifact, b.InstallerInput.ProviderArtifact) {
		return errors.New("locked acquisition input is immutable")
	}
	if a.Completed && (!b.Completed || !reflect.DeepEqual(a.GeneratedLaunch, b.GeneratedLaunch)) {
		return errors.New("completed acquisition is immutable")
	}
	return nil
}
