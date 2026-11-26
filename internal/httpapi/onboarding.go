package httpapi

import (
	"context"
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/server"
)

type providersOutput struct {
	Body struct {
		Providers []provider.Descriptor `json:"providers"`
	}
}

func guidedDefinition(ctx context.Context, draft provider.OnboardingDraft, dependencies ProviderDependencies) (server.Definition, error) {
	wizard, ok := dependencies.Wizards(draft.Kind)
	if !ok || wizard == nil {
		return server.Definition{}, huma.Error400BadRequest("The selected provider is not supported.")
	}
	description, err := wizard.Describe(ctx, draft)
	if err != nil {
		return server.Definition{}, problemAPIError(err, "Onboarding parameters could not be validated.")
	}
	if !description.CanSubmit {
		if description.Catalog != nil && description.Catalog.State == provider.CatalogUnavailable {
			return server.Definition{}, huma.Error503ServiceUnavailable("A required catalog is unavailable. Retry.")
		}
		return server.Definition{}, huma.Error400BadRequest("Onboarding parameters are incomplete or invalid.")
	}
	return declarationDefinition(draft, dependencies)
}

func normalizeDraft(draft provider.OnboardingDraft, dependencies ProviderDependencies) (server.ProviderDefinition, []server.Diagnostic, error) {
	codec, ok := dependencies.Codecs(draft.Kind)
	if !ok || codec == nil {
		return server.ProviderDefinition{}, nil, huma.Error400BadRequest("The selected provider is not supported.")
	}
	value, err := draft.DefinitionInput()
	if err != nil {
		return server.ProviderDefinition{}, nil, problemAPIError(err, "The instance draft is invalid.")
	}
	normalized, diagnostics := codec.Normalize(value)
	diagnostics = append(diagnostics, draft.CommonDiagnostics(normalized)...)
	diagnostics = append(diagnostics, provider.RuntimeDiagnostics(draft)...)
	return normalized, diagnostics, nil
}

// Imported declarations use the same codec/envelope rules as portable adoption,
// not a live catalog's availability or its list of current recommendations.
func declarationDefinition(draft provider.OnboardingDraft, dependencies ProviderDependencies) (server.Definition, error) {
	normalized, diagnostics, err := normalizeDraft(draft, dependencies)
	if err != nil {
		return server.Definition{}, err
	}
	for _, diagnostic := range diagnostics {
		if diagnostic.IsError() {
			return server.Definition{}, huma.Error400BadRequest("Onboarding parameters are incomplete or invalid.")
		}
	}
	return normalized.Definition(), nil
}

type describeInput struct {
	Body        json.RawMessage
	Declaration bool `query:"declaration"`
}
type describeOutput struct {
	Body provider.OnboardingDescription
}

func registerOnboarding(api huma.API, dependencies ProviderDependencies) {
	h := &onboardingHandler{providers: dependencies}
	huma.Get(api, "/api/v1/providers", h.listProviders)
	huma.Post(api, "/api/v1/onboarding/describe", h.describe)
}

type onboardingHandler struct{ providers ProviderDependencies }

func (h *onboardingHandler) listProviders(context.Context, *struct{}) (*providersOutput, error) {
	output := &providersOutput{}
	output.Body.Providers = append([]provider.Descriptor{}, h.providers.Descriptors...)
	return output, nil
}

func (h *onboardingHandler) describe(ctx context.Context, input *describeInput) (*describeOutput, error) {
	var draft provider.OnboardingDraft
	if err := json.Unmarshal(input.Body, &draft); err != nil {
		return nil, huma.Error400BadRequest("The onboarding parameters are invalid.")
	}
	wizard, ok := h.providers.Wizards(draft.Kind)
	if !ok || wizard == nil {
		return nil, huma.Error400BadRequest("The selected provider is not supported.")
	}
	describe := wizard.Describe
	if declaration, ok := wizard.(provider.DeclarationWizard); input.Declaration && ok {
		describe = declaration.DescribeDeclaration
	}
	result, err := describe(ctx, draft)
	if err != nil {
		return nil, problemAPIError(err, "The onboarding description could not be loaded.")
	}
	if input.Declaration {
		_, diagnostics, err := normalizeDraft(draft, h.providers)
		if err != nil {
			return nil, err
		}
		result.Diagnostics = diagnostics
		result.MissingParameters = []string{}
		result.Catalog = nil
		result.CanSubmit = true
		for _, diagnostic := range diagnostics {
			if diagnostic.IsError() {
				result.CanSubmit = false
			}
		}
	}
	return &describeOutput{Body: result}, nil
}
