package minecraft

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
	java "github.com/tassis/rootlet/internal/runtime/java"
	"github.com/tassis/rootlet/internal/server"
)

func Descriptor() provider.Descriptor {
	return provider.Descriptor{Kind: DriverID, Label: "Minecraft Java", Capabilities: []string{"lifecycle", "console", "settings", "actions", "onboarding"}}
}

func (p *Provider) PublicConfig(input server.DefinitionSnapshot) (json.RawMessage, error) {
	definition, err := input.Decode()
	if err != nil {
		return nil, err
	}
	config, err := ReadConfig(definition.Definition())
	if err != nil {
		return nil, err
	}
	// Explicit allowlist, independent of future private config fields.
	return json.Marshal(struct {
		Version         string  `json:"version,omitempty"`
		Platform        string  `json:"platform"`
		PlatformVersion *string `json:"platformVersion"`
	}{config.Version, config.Platform, config.PlatformVersion})
}

func (p *Provider) ReadSettings(ctx context.Context) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	settings, err := p.ServerSettings()
	if err != nil {
		return nil, ClassifyError(err)
	}
	return json.Marshal(settings)
}

func (p *Provider) UpdateSettings(ctx context.Context, data json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var input struct {
		Properties map[string]string `json:"properties,omitempty"`
		Raw        *string           `json:"raw,omitempty"`
		Revision   string            `json:"revision"`
	}
	if err := strictJSON(data, &input); err != nil || len(input.Revision) != 64 || (input.Raw != nil && input.Properties != nil) {
		return nil, ClassifyError(validationError("invalid settings parameters"))
	}
	var result ServerSettings
	var err error
	if input.Raw != nil {
		result, err = p.ReplaceServerProperties(*input.Raw, input.Revision)
	} else {
		result, err = p.UpdateServerSettings(input.Properties, input.Revision)
	}
	if err != nil {
		return nil, ClassifyError(err)
	}
	return json.Marshal(result)
}

func (p *Provider) Invoke(ctx context.Context, action string, params json.RawMessage) (provider.ActionResult, error) {
	if err := ctx.Err(); err != nil {
		return provider.ActionResult{}, err
	}
	if action != "accept-eula" {
		return provider.ActionResult{}, &server.Problem{Category: server.ProblemInvalid, Code: "unsupported-action", Message: "The requested provider action is not supported."}
	}
	if len(params) > 0 {
		var empty struct{}
		if err := strictJSON(params, &empty); err != nil || strings.TrimSpace(string(params)) == "null" {
			return provider.ActionResult{}, &server.Problem{Category: server.ProblemInvalid, Code: "invalid-action-input", Message: "This action does not accept parameters."}
		}
	}
	if err := p.AcceptEULA(); err != nil {
		return provider.ActionResult{}, ClassifyError(err)
	}
	return provider.ActionResult{Message: "Minecraft EULA accepted"}, nil
}

func ClassifyError(err error) error {
	if err == nil {
		return nil
	}
	var existing *server.Problem
	if errors.As(err, &existing) {
		return err
	}
	problem := &server.Problem{Category: server.ProblemInternal, Code: "provider-failure", Message: "The provider operation could not be completed. Review Rootlet logs.", Cause: err}
	var validation *ServerSettingsValidationError
	var configuration *ConfigError
	var externalJava *java.ExternalError
	var integrityJava *java.IntegrityError
	var validationJava *java.ValidationError
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, ErrJavaInstallerUnavailable), errors.Is(err, java.ErrInstallLocked), errors.Is(err, java.ErrManagedSlotConflict), errors.As(err, &validationJava):
		problem.Category, problem.Code, problem.Message = server.ProblemConflict, "runtime-unavailable", "The runtime or operation is unavailable in the current state. Configure it and retry."
	case errors.Is(err, ErrEULANotAccepted):
		problem.Category, problem.Code, problem.Message = server.ProblemConflict, "license-required", "Accept the Minecraft EULA before starting the server."
	case errors.Is(err, ErrServerSettingsConflict), errors.Is(err, ErrServerPropertiesNotFound), errors.Is(err, managed.ErrConflict), errors.Is(err, server.ErrProviderArtifactConflict), errors.Is(err, server.ErrIdentityImmutable):
		problem.Category, problem.Code, problem.Message = server.ProblemConflict, "provider-conflict", "Provider state changed or is unavailable for this operation. Refresh it and retry."
	case errors.As(err, &validation), errors.As(err, &configuration):
		problem.Category, problem.Code, problem.Message = server.ProblemInvalid, "invalid-provider-input", "Provider settings request is invalid."
	case errors.Is(err, managed.ErrIntegrity), errors.As(err, &integrityJava):
		problem.Category, problem.Code, problem.Message = server.ProblemIntegrity, "provider-integrity", "A required provider resource failed trust verification."
	case errors.Is(err, managed.ErrExternal), errors.Is(err, managed.ErrPolicy), errors.As(err, &externalJava):
		problem.Category, problem.Code, problem.Message = server.ProblemUnavailable, "provider-unavailable", "A required provider resource was unavailable or failed trust verification."
	}
	return problem
}
