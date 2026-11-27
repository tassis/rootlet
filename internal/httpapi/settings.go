package httpapi

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	rootsettings "github.com/tassis/rootlet/internal/settings"
)

type applicationSettingsOutput struct{ Body rootsettings.Document }

type applicationSettingsInput struct {
	Body struct {
		Java struct {
			ManagedDirectory string `json:"managedDirectory"`
		} `json:"java"`
		Revision string `json:"revision" minLength:"64" maxLength:"64"`
	}
}

type applicationSettingsHandler struct {
	store   applicationSettingsStore
	changed func()
}

type applicationSettingsStore interface {
	Load() (rootsettings.Document, error)
	Update(string, string) (rootsettings.Document, error)
}

func registerApplicationSettings(api huma.API, settingsStore *rootsettings.Store, changed func()) {
	h := &applicationSettingsHandler{store: settingsStore, changed: changed}
	huma.Get(api, "/api/v1/settings", h.get)
	huma.Put(api, "/api/v1/settings", h.update)
}

func (h *applicationSettingsHandler) get(ctx context.Context, input *struct{}) (*applicationSettingsOutput, error) {
	settings, err := h.store.Load()
	if err != nil {
		return nil, huma.Error500InternalServerError("Rootlet settings could not be read.")
	}
	return &applicationSettingsOutput{Body: settings}, nil
}

func (h *applicationSettingsHandler) update(ctx context.Context, input *applicationSettingsInput) (*applicationSettingsOutput, error) {
	settings, err := h.store.Update(input.Body.Java.ManagedDirectory, input.Body.Revision)
	if settings.Revision != "" && settings.Revision != input.Body.Revision {
		notifyInstanceMutation(h.changed, nil) // Commit provenance overrides error classification.
	} else if err != nil {
		notifyInstanceMutation(h.changed, err)
	}
	if err != nil {
		return nil, settingsAPIError(err)
	}
	return &applicationSettingsOutput{Body: settings}, nil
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
