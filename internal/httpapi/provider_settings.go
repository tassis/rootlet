package httpapi

import (
	"context"
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"
)

type serverSettingsOutput struct{ Body map[string]json.RawMessage }
type serverSettingsInput struct{ Body map[string]json.RawMessage }

func registerProviderSettings(api huma.API, dependencies ProviderDependencies, changed func()) {
	h := &providerHandler{providers: dependencies, changed: changed}
	huma.Get(api, "/api/v1/instance/provider", h.readSettings)
	huma.Put(api, "/api/v1/instance/provider", h.updateSettings)
}

func (h *providerHandler) readSettings(ctx context.Context, input *struct{}) (*serverSettingsOutput, error) {
	services, err := h.providers.current()
	if err != nil {
		return nil, providerReadError(err, "read provider settings")
	}
	if services.Settings == nil {
		return nil, huma.Error409Conflict("The current provider has no settings capability.")
	}
	settings, err := services.Settings.ReadSettings(ctx)
	if err != nil {
		return nil, serverSettingsAPIError(classifyProviderError(services, err), "read")
	}
	return publicSettings(settings)
}

func (h *providerHandler) updateSettings(ctx context.Context, input *serverSettingsInput) (*serverSettingsOutput, error) {
	services, selectionErr := h.providers.current()
	if selectionErr != nil {
		return nil, providerReadError(selectionErr, "update provider settings")
	}
	if services.Settings == nil {
		return nil, huma.Error409Conflict("The current provider has no settings capability.")
	}
	data, err := json.Marshal(input.Body)
	if err != nil || input.Body == nil {
		return nil, huma.Error400BadRequest("Provider settings must be an object.")
	}
	settings, err := services.Settings.UpdateSettings(ctx, data)
	err = classifyProviderError(services, err)
	notifyInstanceMutation(h.changed, err)
	if err != nil {
		return nil, serverSettingsAPIError(err, "save")
	}
	return publicSettings(settings)
}

func publicSettings(data json.RawMessage) (*serverSettingsOutput, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return nil, huma.Error500InternalServerError("Provider settings could not be loaded.")
	}
	return &serverSettingsOutput{Body: object}, nil
}

func serverSettingsAPIError(err error, action string) error {
	if action == "read" {
		return problemAPIError(err, "Server settings could not be read.")
	}
	return problemAPIError(err, "Server settings could not be saved.")
}
