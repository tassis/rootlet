package minecraft

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
	"github.com/tassis/rootlet/internal/server"
)

type Config struct {
	Version         string  `json:"version,omitempty" toml:"version,omitempty"`
	Platform        string  `json:"platform" toml:"platform"`
	PlatformVersion *string `json:"platformVersion" toml:"platform_version,omitempty"`
}

type Codec struct{}

// ReadConfig is the typed boundary used by operational game services after the
// common store has validated and selected the definition's codec.
func ReadConfig(definition server.Definition) (Config, error) {
	var config Config
	if err := strictJSON(definition.Config, &config); err != nil {
		return config, err
	}
	if bytes.Equal(bytes.TrimSpace(definition.Config), []byte("null")) {
		return config, errors.New("game configuration is missing")
	}
	return config, nil
}

func NewCodec() *Codec { return &Codec{} }

var exactVersion = regexp.MustCompile(`^[0-9][0-9A-Za-z]*(?:[._+\-][0-9A-Za-z]+)*$`)
var ErrIdentityImmutable = server.ErrIdentityImmutable

func configDiagnostic(code, path, message string) server.Diagnostic {
	return server.Diagnostic{Severity: server.SeverityError, Code: code, Path: path, Message: message}
}

func strictJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("expected one JSON value")
	}
	return nil
}

func (c *Codec) DecodePortable(source string, input server.DefinitionSnapshot) (server.ProviderDefinition, []server.Diagnostic) {
	definition, err := input.Decode()
	if err != nil {
		return definition, []server.Diagnostic{configDiagnostic("invalid-definition", "$", "Invalid common definition.")}
	}
	var tables map[string]toml.Primitive
	metadata, err := toml.Decode(source, &tables)
	if err != nil {
		return definition, []server.Diagnostic{configDiagnostic(server.DiagnosticSyntaxError, "$", "Invalid TOML document.")}
	}
	table, exists := tables[DriverID]
	if !exists {
		return definition, []server.Diagnostic{configDiagnostic(server.DiagnosticMissingField, DriverID, "The selected game configuration table is required.")}
	}
	var config Config
	if err := metadata.PrimitiveDecode(table, &config); err != nil {
		return definition, []server.Diagnostic{configDiagnostic(server.DiagnosticInvalidFieldType, DriverID, "Invalid game configuration field type.")}
	}
	diagnostics := []server.Diagnostic{}
	for _, key := range metadata.Undecoded() {
		if len(key) > 0 && key[0] == DriverID {
			diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticUnknownField, key.String(), "Unknown game configuration field."))
		}
	}
	definition.Config, _ = json.Marshal(config)
	normalized, more := c.normalize(definition, input)
	return normalized, append(diagnostics, more...)
}

func (c *Codec) Normalize(input server.DefinitionSnapshot) (server.ProviderDefinition, []server.Diagnostic) {
	definition, err := input.Decode()
	if err != nil {
		return definition, []server.Diagnostic{configDiagnostic("invalid-definition", "$", "Invalid definition.")}
	}
	return c.normalize(definition, input)
}

func (c *Codec) normalize(definition server.ProviderDefinition, input server.DefinitionSnapshot) (server.ProviderDefinition, []server.Diagnostic) {
	diagnostics := []server.Diagnostic{}
	var config Config
	if err := strictJSON(definition.Config, &config); err != nil || bytes.Equal(bytes.TrimSpace(definition.Config), []byte("null")) {
		return definition, []server.Diagnostic{configDiagnostic(server.DiagnosticInvalidFieldType, "config", "Game configuration must be an object with known fields.")}
	}
	if definition.Kind != DriverID {
		diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticUnsupportedCombination, "kind", "This codec does not support the selected kind."))
	}
	managed := definition.Setup.Mode == server.SetupManaged
	if managed && (definition.Process.Family != server.FamilyJava || definition.Process.Java == nil) {
		diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticUnsupportedCombination, "process", "Managed preparation requires a direct Java process."))
	}
	if managed && config.Version == "" {
		diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticMissingField, "config.version", "A game version is required."))
	}
	if config.Version != "" && !exactVersion.MatchString(config.Version) {
		diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticInvalidValue, "config.version", "An exact game version is required."))
	}
	switch config.Platform {
	case "vanilla":
		if config.PlatformVersion != nil {
			diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticConflictingFields, "config.platformVersion", "Vanilla does not accept a loader version."))
		}
	case "fabric", "neoforge", "forge":
		if managed && config.PlatformVersion == nil {
			diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticMissingField, "config.platformVersion", "A loader version is required."))
		}
		if !managed && (config.Version == "") != (config.PlatformVersion == nil) {
			diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticConflictingFields, "config", "Game and loader versions must both be present or absent."))
		}
		if config.PlatformVersion != nil && !exactVersion.MatchString(*config.PlatformVersion) {
			diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticInvalidValue, "config.platformVersion", "An exact loader version is required."))
		}
	default:
		diagnostics = append(diagnostics, configDiagnostic(server.DiagnosticInvalidValue, "config.platform", "Choose vanilla, fabric, neoforge or forge."))
	}
	if !input.Declared("process.stop") && definition.Process.Stop.Method == "" {
		command, timeout := "stop", 30
		definition.Process.Stop = server.StopPolicy{Method: "stdin", Command: &command, TimeoutSeconds: &timeout}
	}
	definition.Config, _ = json.Marshal(config)
	return definition, diagnostics
}

func (c *Codec) EncodePortable(input server.DefinitionSnapshot) ([]byte, error) {
	definition, diagnostics := c.Normalize(input)
	if len(diagnostics) > 0 {
		return nil, &ConfigError{Diagnostics: diagnostics}
	}
	var config Config
	if err := strictJSON(definition.Config, &config); err != nil {
		return nil, err
	}
	var output bytes.Buffer
	if err := toml.NewEncoder(&output).Encode(map[string]Config{definition.Kind: config}); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

type ConfigError struct{ Diagnostics []server.Diagnostic }

func (e *ConfigError) Error() string { return "Game configuration is invalid." }

func (c *Codec) ValidateUpdate(current, next server.DefinitionSnapshot) error {
	before, oldDiagnostics := c.Normalize(current)
	after, diagnostics := c.Normalize(next)
	if len(oldDiagnostics) > 0 {
		return &ConfigError{Diagnostics: oldDiagnostics}
	}
	if len(diagnostics) > 0 {
		return &ConfigError{Diagnostics: diagnostics}
	}
	if before.Kind != after.Kind || !bytes.Equal(before.Config, after.Config) || !reflect.DeepEqual(before.Setup, after.Setup) {
		return ErrIdentityImmutable
	}
	return nil
}

// LocalConfig is private adoption/preparation authority, never a public view.
type LocalConfig = server.ProviderLocalState

func (c *Codec) AdoptionInputs(input server.DefinitionSnapshot) ([]server.AdoptionInput, error) {
	definition, err := input.Decode()
	if err != nil {
		return nil, err
	}
	if definition.Setup.Mode == server.SetupManaged && definition.Setup.Managed != nil && definition.Setup.Managed.Installer != nil {
		return []server.AdoptionInput{{Path: *definition.Setup.Managed.Installer}}, nil
	}
	return nil, nil
}

func (c *Codec) InitializeLocal(input server.DefinitionSnapshot, inputs []server.VerifiedInput) (server.ProviderLocalState, error) {
	definition, diagnostics := c.Normalize(input)
	if len(diagnostics) > 0 {
		return LocalConfig{}, &ConfigError{Diagnostics: diagnostics}
	}
	local := LocalConfig{}
	if definition.Setup.Mode == server.SetupManaged {
		state := &server.ManagedLocalState{InstallerInput: server.InstallerInput{Source: "provider"}}
		if definition.Setup.Managed != nil && definition.Setup.Managed.Installer != nil {
			path := *definition.Setup.Managed.Installer
			for _, verified := range inputs {
				if verified.Path == path {
					digest := verified.SHA256
					state.InstallerInput = server.InstallerInput{Source: "bundled", Path: &path, SHA256: &digest}
					break
				}
			}
			if state.InstallerInput.Source != "bundled" {
				return LocalConfig{}, errors.New("verified bundled installer input is required")
			}
		}
		local.Managed = state
	}
	data, err := json.Marshal(local)
	if err != nil {
		return LocalConfig{}, err
	}
	if err := c.ValidateLocal(input, string(data)); err != nil {
		return LocalConfig{}, err
	}
	return local, nil
}

func (c *Codec) ValidateLocal(input server.DefinitionSnapshot, raw string) error {
	definition, diagnostics := c.Normalize(input)
	if len(diagnostics) > 0 {
		return &ConfigError{Diagnostics: diagnostics}
	}
	var local LocalConfig
	if err := strictJSON([]byte(raw), &local); err != nil || strings.TrimSpace(raw) == "null" {
		return errors.New("invalid provider local state")
	}
	if len(local.Data) > 0 && string(bytes.TrimSpace(local.Data)) != "null" && string(bytes.TrimSpace(local.Data)) != "{}" {
		return errors.New("unknown provider private state")
	}
	if definition.Setup.Mode != server.SetupManaged {
		if local.Managed != nil {
			return errors.New("inactive managed state is forbidden")
		}
		return nil
	}
	state := local.Managed
	if state == nil || definition.Setup.Managed == nil {
		return errors.New("managed local authority is required")
	}
	installer := state.InstallerInput
	if definition.Setup.Managed.Installer != nil {
		if installer.Source != "bundled" || installer.Path == nil || *installer.Path != *definition.Setup.Managed.Installer || installer.SHA256 == nil || !validSHA256(*installer.SHA256) || installer.ProviderArtifact != nil {
			return errors.New("bundled input differs from adopted setup")
		}
	} else {
		if installer.Source != "provider" || installer.Path != nil || installer.SHA256 != nil {
			return errors.New("invalid provider input authority")
		}
		if installer.ProviderArtifact != nil {
			if err := managed.ValidateProviderArtifact(*installer.ProviderArtifact); err != nil {
				return err
			}
		}
		if state.Completed && installer.ProviderArtifact == nil {
			return errors.New("provider artifact must be locked before completion")
		}
	}
	if state.Completed != (state.GeneratedLaunch != nil) {
		return errors.New("completion and generated launch must change together")
	}
	if state.GeneratedLaunch != nil {
		launch := state.GeneratedLaunch
		if launch.Mode == "jar" {
			if launch.Jar == nil || launch.UnixArgsFile != nil || launch.WindowsArgsFile != nil {
				return errors.New("invalid generated jar launch")
			}
		} else if launch.Mode == "argfile" {
			if launch.Jar != nil || (launch.UnixArgsFile == nil && launch.WindowsArgsFile == nil) {
				return errors.New("invalid generated argfile launch")
			}
		} else {
			return errors.New("invalid generated launch mode")
		}
		for _, path := range []*string{launch.Jar, launch.UnixArgsFile, launch.WindowsArgsFile} {
			if path != nil && !canonicalRelativePath(*path) {
				return errors.New("invalid generated launch path")
			}
		}
	}
	return nil
}

func (c *Codec) ValidateTransition(input server.DefinitionSnapshot, current, next string) error {
	if err := c.ValidateLocal(input, current); err != nil {
		return err
	}
	if err := c.ValidateLocal(input, next); err != nil {
		return err
	}
	var before, after LocalConfig
	_ = strictJSON([]byte(current), &before)
	_ = strictJSON([]byte(next), &after)
	if before.Managed == nil {
		if !reflect.DeepEqual(before, after) {
			return ErrIdentityImmutable
		}
		return nil
	}
	a, b := before.Managed, after.Managed
	if b == nil || a.InstallerInput.Source != b.InstallerInput.Source || !reflect.DeepEqual(a.InstallerInput.Path, b.InstallerInput.Path) || !reflect.DeepEqual(a.InstallerInput.SHA256, b.InstallerInput.SHA256) {
		return ErrIdentityImmutable
	}
	if a.InstallerInput.ProviderArtifact != nil && !reflect.DeepEqual(a.InstallerInput.ProviderArtifact, b.InstallerInput.ProviderArtifact) {
		return errors.New("locked artifact is immutable")
	}
	if a.Completed && (!b.Completed || !reflect.DeepEqual(a.GeneratedLaunch, b.GeneratedLaunch)) {
		return errors.New("completed preparation is immutable")
	}
	return nil
}

func validSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func canonicalRelativePath(value string) bool {
	if value == "" || strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\\:\x00") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

var _ server.KindCodec = (*Codec)(nil)
