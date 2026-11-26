package httpapi

import (
	"context"
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tassis/rootlet/internal/provider"
)

type providersOutput struct {
	Body struct {
		Providers []provider.Descriptor `json:"providers"`
	}
}
type describeInput struct{ Body json.RawMessage }
type describeOutput struct {
	Body provider.OnboardingDescription
}

func registerOnboarding(api huma.API, dependencies ProviderDependencies) {
	huma.Get(api, "/api/v1/providers", func(context.Context, *struct{}) (*providersOutput, error) {
		output := &providersOutput{}
		output.Body.Providers = append([]provider.Descriptor{}, dependencies.Descriptors...)
		return output, nil
	})
	huma.Post(api, "/api/v1/onboarding/describe", func(ctx context.Context, input *describeInput) (*describeOutput, error) {
		var draft provider.OnboardingDraft
		if err := json.Unmarshal(input.Body, &draft); err != nil {
			return nil, huma.Error400BadRequest("The onboarding parameters are invalid.")
		}
		wizard, ok := dependencies.Wizards(draft.Kind)
		if !ok || wizard == nil {
			return nil, huma.Error400BadRequest("The selected provider is not supported.")
		}
		result, err := wizard.Describe(ctx, draft)
		if err != nil {
			return nil, problemAPIError(err, "The onboarding description could not be loaded.")
		}
		return &describeOutput{Body: result}, nil
	})
}
