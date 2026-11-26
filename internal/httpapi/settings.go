package httpapi

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	rootsettings "github.com/tassis/rootlet/internal/settings"
)

type serverSettingsOutput struct{ Body map[string]json.RawMessage }
type serverSettingsInput struct{ Body map[string]json.RawMessage }

type applicationSettingsOutput struct{ Body rootsettings.Document }

type applicationSettingsInput struct {
	Body struct {
		Java struct {
			ManagedDirectory string `json:"managedDirectory"`
		} `json:"java"`
		Revision string `json:"revision" minLength:"64" maxLength:"64"`
	}
}

func registerApplicationSettings(api huma.API, settingsStore *rootsettings.Store) {
	huma.Get(api, "/api/v1/settings", func(ctx context.Context, input *struct{}) (*applicationSettingsOutput, error) {
		settings, err := settingsStore.Load()
		if err != nil {
			return nil, huma.Error500InternalServerError("Rootlet settings could not be read.")
		}
		return &applicationSettingsOutput{Body: settings}, nil
	})
	huma.Put(api, "/api/v1/settings", func(ctx context.Context, input *applicationSettingsInput) (*applicationSettingsOutput, error) {
		settings, err := settingsStore.Update(input.Body.Java.ManagedDirectory, input.Body.Revision)
		if err != nil {
			return nil, settingsAPIError(err)
		}
		return &applicationSettingsOutput{Body: settings}, nil
	})
}

func registerProviderSettings(api huma.API, dependencies ProviderDependencies) {
	huma.Get(api, "/api/v1/instance/provider", func(ctx context.Context, input *struct{}) (*serverSettingsOutput, error) {
		services, err := dependencies.current()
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
	})
	huma.Put(api, "/api/v1/instance/provider", func(ctx context.Context, input *serverSettingsInput) (*serverSettingsOutput, error) {
		services, selectionErr := dependencies.current()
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
		if err != nil {
			return nil, serverSettingsAPIError(classifyProviderError(services, err), "save")
		}
		return publicSettings(settings)
	})
}

func publicSettings(data json.RawMessage) (*serverSettingsOutput, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return nil, huma.Error500InternalServerError("Provider settings could not be loaded.")
	}
	return &serverSettingsOutput{Body: object}, nil
}

func settingsAPIError(err error) error {
	if errors.Is(err, rootsettings.ErrConflict) {
		return huma.Error409Conflict("Rootlet settings changed. Refresh them and retry the update.")
	}
	var validation *rootsettings.ValidationError
	if errors.As(err, &validation) {
		return huma.Error400BadRequest("Rootlet settings request is invalid.")
	}
	return huma.Error500InternalServerError("Rootlet settings could not be saved.")
}

func serverSettingsAPIError(err error, action string) error {
	if action == "read" {
		return problemAPIError(err, "Server settings could not be read.")
	}
	return problemAPIError(err, "Server settings could not be saved.")
}
