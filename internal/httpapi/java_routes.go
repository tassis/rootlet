package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
)

type JavaRuntimeService interface {
	Inventory(context.Context) (runtimejava.Inventory, error)
	Available(context.Context) (runtimejava.Catalog, error)
	Install(context.Context, int) (runtimejava.Descriptor, error)
}

type javaInventoryOutput struct {
	Body javaInventory
}

type javaCatalogOutput struct {
	Body runtimejava.Catalog
}

type javaInstallInput struct {
	Body struct {
		Major int `json:"major"`
	}
}

type javaInstallOutput struct {
	Body javaRuntimeDescriptor
}

type javaInventory struct {
	Runtimes []javaRuntimeDescriptor `json:"runtimes"`
}

type javaRuntimeDescriptor struct {
	ID                string               `json:"id"`
	DisplayName       string               `json:"displayName"`
	Vendor            string               `json:"vendor,omitempty"`
	Version           string               `json:"version,omitempty"`
	Major             int                  `json:"major,omitempty"`
	Source            string               `json:"source"`
	Valid             bool                 `json:"valid"`
	UnavailableReason string               `json:"unavailableReason,omitempty" enum:"probe-failed,unavailable"`
	Architecture      string               `json:"architecture,omitempty"`
	InstalledRelease  *runtimejava.Release `json:"installedRelease,omitempty"`
	AvailableRelease  *runtimejava.Release `json:"availableRelease,omitempty"`
}

func publicJavaInventory(inventory runtimejava.Inventory) javaInventory {
	public := javaInventory{Runtimes: make([]javaRuntimeDescriptor, 0, len(inventory.Runtimes))}
	for _, runtime := range inventory.Runtimes {
		public.Runtimes = append(public.Runtimes, publicJavaRuntime(runtime))
	}
	return public
}

func publicJavaRuntime(runtime runtimejava.Descriptor) javaRuntimeDescriptor {
	public := javaRuntimeDescriptor{
		ID: runtime.ID, DisplayName: runtime.DisplayName, Vendor: runtime.Vendor, Version: runtime.Version,
		Major: runtime.Major, Source: runtime.Source, Valid: runtime.Valid, Architecture: runtime.Architecture,
		InstalledRelease: runtime.InstalledRelease, AvailableRelease: runtime.AvailableRelease,
	}
	if !runtime.Valid {
		public.UnavailableReason = "unavailable"
		if strings.TrimSpace(runtime.Error) != "" {
			public.UnavailableReason = "probe-failed"
		}
	}
	return public
}

func registerJavaRoutes(api huma.API, javaService JavaRuntimeService, changed func()) {
	h := &javaHandler{service: javaService, changed: changed}
	huma.Get(api, "/api/v1/java/inventory", h.inventory)
	huma.Get(api, "/api/v1/java/catalog", h.catalog)
	huma.Post(api, "/api/v1/java/install", h.install)
}

type javaHandler struct {
	service JavaRuntimeService
	changed func()
}

func (h *javaHandler) inventory(ctx context.Context, input *struct{}) (*javaInventoryOutput, error) {
	inventory, err := h.service.Inventory(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("read Java runtime inventory")
	}
	return &javaInventoryOutput{Body: publicJavaInventory(inventory)}, nil
}

func (h *javaHandler) catalog(ctx context.Context, input *struct{}) (*javaCatalogOutput, error) {
	catalog, err := h.service.Available(ctx)
	if err != nil {
		return nil, javaAPIError(err, "load Java runtime catalog")
	}
	return &javaCatalogOutput{Body: catalog}, nil
}

func (h *javaHandler) install(ctx context.Context, input *javaInstallInput) (*javaInstallOutput, error) {
	runtime, err := h.service.Install(ctx, input.Body.Major)
	notifyInstanceMutation(h.changed, err)
	if err != nil {
		return nil, javaAPIError(err, "install Java runtime")
	}
	return &javaInstallOutput{Body: publicJavaRuntime(runtime)}, nil
}

func javaAPIError(err error, action string) error {
	var validation *runtimejava.ValidationError
	if errors.As(err, &validation) {
		return huma.Error400BadRequest("Java runtime request is invalid.")
	}
	if errors.Is(err, runtimejava.ErrInstallLocked) {
		return huma.Error409Conflict("another Java runtime installation is already in progress")
	}
	if errors.Is(err, runtimejava.ErrManagedSlotConflict) {
		return huma.Error409Conflict("the managed Java slot cannot be updated safely")
	}
	var external *runtimejava.ExternalError
	var integrity *runtimejava.IntegrityError
	if errors.As(err, &external) || errors.As(err, &integrity) {
		return huma.NewError(http.StatusBadGateway, action+" failed because the runtime provider returned an invalid or unavailable response")
	}
	return huma.Error500InternalServerError(action)
}
