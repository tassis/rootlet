package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
)

type ProviderDependencies struct {
	Configuration *serverconfig.Service
	Codecs        server.CodecLookup
	Services      provider.ServicesLookup
	Wizards       provider.WizardLookup
	Descriptors   []provider.Descriptor
}

func (d ProviderDependencies) current() (provider.Services, error) {
	current, err := d.Configuration.EnsureAdopted()
	if err != nil {
		return provider.Services{}, err
	}
	services, ok := d.Services(current.Document.Definition.Kind)
	if !ok || (services.Kind != "" && services.Kind != current.Document.Definition.Kind) {
		return provider.Services{}, &server.Problem{Category: server.ProblemConflict, Code: "provider-unavailable", Message: "The configured provider is unavailable."}
	}
	return services, nil
}

func classifyProviderError(services provider.Services, err error) error {
	if err != nil && services.ClassifyError != nil {
		return services.ClassifyError(err)
	}
	return err
}

func providerReadError(err error, action string) error {
	var problem *server.Problem
	if errors.As(err, &problem) {
		return problemAPIError(err, action)
	}
	return instanceReadAPIError(err, action)
}

type providerActionInput struct {
	Body struct {
		Action string          `json:"action" minLength:"1" maxLength:"64"`
		Params json.RawMessage `json:"params,omitempty"`
	}
}
type providerActionOutput struct{ Body provider.ActionResult }

type providerHandler struct {
	providers ProviderDependencies
	changed   func()
}

func registerProviderActions(api huma.API, dependencies ProviderDependencies, changed func()) {
	h := &providerHandler{providers: dependencies, changed: changed}
	huma.Post(api, "/api/v1/instance/actions", h.invokeAction)
}

func (h *providerHandler) invokeAction(ctx context.Context, input *providerActionInput) (*providerActionOutput, error) {
	services, err := h.providers.current()
	if err != nil {
		return nil, providerReadError(err, "invoke provider action")
	}
	if services.Actions == nil {
		return nil, huma.Error409Conflict("The current provider has no action capability.")
	}
	result, err := services.Actions.Invoke(ctx, input.Body.Action, input.Body.Params)
	err = classifyProviderError(services, err)
	notifyInstanceMutation(h.changed, err)
	if err != nil {
		return nil, problemAPIError(err, "The provider action could not be completed.")
	}
	result.Message = sanitizedPublicText(result.Message)
	return &providerActionOutput{Body: result}, nil
}

func publicConfiguration(snapshot lifecycle.ConfigurationSnapshot, lookup provider.ServicesLookup) (lifecycle.ConfigurationSnapshot, error) {
	snapshot = sanitizedConfiguration(snapshot)
	if snapshot.Definition == nil {
		return snapshot, nil
	}
	definition := *snapshot.Definition
	services, ok := lookup(definition.Kind)
	if !ok || (services.Kind != "" && services.Kind != definition.Kind) {
		return snapshot, errors.New("provider projection unavailable")
	}
	if services.DefinitionView == nil {
		var empty map[string]json.RawMessage
		if err := json.Unmarshal(definition.Config, &empty); err != nil || empty == nil || len(empty) != 0 {
			return snapshot, errors.New("provider public projection is required")
		}
		definition.Config = json.RawMessage(`{}`)
	} else {
		input, err := server.NewDefinitionSnapshot(definition.ProviderDefinition(), []string{"process.stop"})
		if err != nil {
			return snapshot, err
		}
		config, err := services.DefinitionView.PublicConfig(input)
		if err != nil {
			return snapshot, err
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(config, &object); err != nil || object == nil {
			return snapshot, errors.New("invalid public provider configuration")
		}
		definition.Config = append(json.RawMessage(nil), config...)
	}
	snapshot.Definition = &definition
	return snapshot, nil
}

// Only the provider's public identity can round-trip through an update request.
// Preserve canonical private config after comparison; the revision still guards
// the subsequent operation in lifecycle/serverconfig against a concurrent write.
func runtimeUpdate(ctx context.Context, manager *lifecycle.Manager, input lifecycle.ConfigurationUpdate, dependencies ProviderDependencies) (lifecycle.ConfigurationUpdate, error) {
	current, err := manager.Configuration()
	if err != nil {
		return input, err
	}
	if current.Definition == nil {
		return input, errors.New("instance is not initialized")
	}
	if !current.IdentityLocked {
		requested, err := canonicalJSON(input.Definition.Config)
		if err != nil {
			return input, err
		}
		stored, err := canonicalJSON(current.Definition.Config)
		if err != nil {
			return input, err
		}
		changed := input.Definition.Kind != current.Definition.Kind || !bytes.Equal(requested, stored) || !reflect.DeepEqual(input.Definition.Setup, current.Definition.Setup) || input.Definition.Process.Family != current.Definition.Process.Family
		if changed {
			draft := provider.OnboardingDraft{Kind: input.Definition.Kind, Name: input.Definition.Name, Config: input.Definition.Config, Setup: &input.Definition.Setup, Process: &input.Definition.Process, StopDeclared: true}
			if input.Local.Java != nil {
				draft.RuntimeID = input.Local.Java.Runtime
			}
			definition, err := guidedDefinition(ctx, draft, dependencies)
			if err != nil {
				return input, err
			}
			input.Definition = definition
		}
		return input, nil
	}
	public, err := publicConfiguration(current, dependencies.Services)
	if err != nil {
		return input, err
	}
	requestJSON, err := canonicalJSON(input.Definition.Config)
	if err != nil {
		return input, err
	}
	visibleJSON, err := canonicalJSON(public.Definition.Config)
	if err != nil {
		return input, err
	}
	if input.Definition.Kind != current.Definition.Kind || !bytes.Equal(requestJSON, visibleJSON) {
		return input, server.ErrIdentityImmutable
	}
	input.Definition.Config = append(json.RawMessage(nil), current.Definition.Config...)
	return input, nil
}

func canonicalJSON(data []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected one JSON value")
	}
	return json.Marshal(value)
}
