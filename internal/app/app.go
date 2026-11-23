package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	runtimejava "github.com/tassis/rootlet/internal/java"
	"github.com/tassis/rootlet/internal/minecraft"
	rootsettings "github.com/tassis/rootlet/internal/settings"
	webassets "github.com/tassis/rootlet/web"
)

type instanceOutput struct {
	Body minecraft.InstanceSnapshot
}

type runtimeOutput struct {
	Body minecraft.RuntimeSnapshot
}

type logsInput struct {
	After uint64 `query:"after"`
}

type logsOutput struct {
	Body minecraft.LogBatch
}

type actionOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

type commandInput struct {
	Body struct {
		Command string `json:"command" minLength:"1" maxLength:"512"`
	}
}

type serverSettingsOutput struct {
	Body minecraft.ServerSettings
}

type serverSettingsInput struct {
	Body struct {
		Properties map[string]string `json:"properties,omitempty"`
		Raw        *string           `json:"raw,omitempty"`
		Revision   string            `json:"revision" minLength:"64" maxLength:"64"`
	}
}

type instanceSettingsOutput struct {
	Body minecraft.InstanceSettings
}

type instanceSettingsInput struct {
	Body struct {
		Driver    string                        `json:"driver" enum:"minecraft-java,custom"`
		Minecraft *minecraft.LaunchConfig       `json:"minecraft,omitempty"`
		Custom    *minecraft.CustomLaunchConfig `json:"custom,omitempty"`
		Revision  string                        `json:"revision" minLength:"64" maxLength:"64"`
	}
}

type applicationSettingsOutput struct {
	Body rootsettings.Document
}

type applicationSettingsInput struct {
	Body struct {
		Java struct {
			ManagedDirectory string `json:"managedDirectory"`
		} `json:"java"`
		Revision string `json:"revision" minLength:"64" maxLength:"64"`
	}
}

type javaRuntimeService interface {
	Inventory(context.Context) (runtimejava.Inventory, error)
	LocalInventory(context.Context) (runtimejava.Inventory, error)
	Available(context.Context) (runtimejava.Catalog, error)
	Install(context.Context, int) (runtimejava.Descriptor, error)
}

type javaInventoryOutput struct {
	Body runtimejava.Inventory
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
	Body runtimejava.Descriptor
}

type healthOutput struct {
	Body struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
}

func New(manager *minecraft.Manager, version string) (http.Handler, error) {
	settingsStore, err := rootsettings.New(manager.Root())
	if err != nil {
		return nil, fmt.Errorf("initialize Rootlet settings: %w", err)
	}
	userAgent := "Rootlet/" + strings.TrimSpace(version)
	if strings.TrimSpace(version) == "" {
		userAgent = "Rootlet/dev"
	}
	catalog := runtimejava.NewAdoptiumClient(nil, userAgent)
	installer := &runtimejava.Installer{Catalog: catalog, UserAgent: userAgent}
	javaService := runtimejava.NewService(func() (string, error) {
		settings, err := settingsStore.Load()
		if err != nil {
			return "", err
		}
		return settings.Java.EffectiveManagedDirectory, nil
	}, runtimejava.NewDiscoverer(), catalog, installer)
	return newHandler(manager, version, settingsStore, javaService)
}

func newHandler(manager *minecraft.Manager, version string, settingsStore *rootsettings.Store, javaService javaRuntimeService) (http.Handler, error) {
	manager.SetJavaRuntimeInventory(javaService)
	router := chi.NewRouter()
	router.Use(middleware.RequestID, middleware.RealIP, middleware.Recoverer, requestSafety)

	config := huma.DefaultConfig("Rootlet API", version)
	api := humachi.New(router, config)

	huma.Get(api, "/api/v1/health", func(ctx context.Context, input *struct{}) (*healthOutput, error) {
		output := &healthOutput{}
		output.Body.Status = "ok"
		output.Body.Version = version
		return output, nil
	})

	huma.Get(api, "/api/v1/instance", func(ctx context.Context, input *struct{}) (*instanceOutput, error) {
		return &instanceOutput{Body: manager.Instance()}, nil
	})
	huma.Get(api, "/api/v1/settings", func(ctx context.Context, input *struct{}) (*applicationSettingsOutput, error) {
		settings, err := settingsStore.Load()
		if err != nil {
			return nil, huma.Error500InternalServerError("read Rootlet settings", err)
		}
		return &applicationSettingsOutput{Body: settings}, nil
	})
	huma.Put(api, "/api/v1/settings", func(ctx context.Context, input *applicationSettingsInput) (*applicationSettingsOutput, error) {
		settings, err := settingsStore.Update(input.Body.Java.ManagedDirectory, input.Body.Revision)
		if err == nil {
			return &applicationSettingsOutput{Body: settings}, nil
		}
		if errors.Is(err, rootsettings.ErrConflict) {
			return nil, huma.Error409Conflict(err.Error())
		}
		var validationErr *rootsettings.ValidationError
		if errors.As(err, &validationErr) {
			return nil, huma.Error400BadRequest(err.Error())
		}
		return nil, huma.Error500InternalServerError("save Rootlet settings", err)
	})
	huma.Get(api, "/api/v1/java/inventory", func(ctx context.Context, input *struct{}) (*javaInventoryOutput, error) {
		inventory, err := javaService.Inventory(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read Java runtime inventory")
		}
		return &javaInventoryOutput{Body: inventory}, nil
	})
	huma.Get(api, "/api/v1/java/catalog", func(ctx context.Context, input *struct{}) (*javaCatalogOutput, error) {
		catalog, err := javaService.Available(ctx)
		if err != nil {
			return nil, javaAPIError(err, "load Java runtime catalog")
		}
		return &javaCatalogOutput{Body: catalog}, nil
	})
	huma.Post(api, "/api/v1/java/install", func(ctx context.Context, input *javaInstallInput) (*javaInstallOutput, error) {
		runtime, err := javaService.Install(ctx, input.Body.Major)
		if err != nil {
			return nil, javaAPIError(err, "install Java runtime")
		}
		return &javaInstallOutput{Body: runtime}, nil
	})
	huma.Get(api, "/api/v1/instance/settings", func(ctx context.Context, input *struct{}) (*instanceSettingsOutput, error) {
		settings, err := manager.InstanceSettings()
		if err != nil {
			return nil, huma.Error409Conflict(err.Error())
		}
		return &instanceSettingsOutput{Body: settings}, nil
	})
	huma.Put(api, "/api/v1/instance/settings", func(ctx context.Context, input *instanceSettingsInput) (*instanceSettingsOutput, error) {
		settings, err := manager.UpdateInstanceSettings(minecraft.InstanceSettingsUpdate{
			Driver:    input.Body.Driver,
			Minecraft: input.Body.Minecraft,
			Custom:    input.Body.Custom,
			Revision:  input.Body.Revision,
		})
		if err == nil {
			return &instanceSettingsOutput{Body: settings}, nil
		}
		if errors.Is(err, minecraft.ErrInstanceSettingsConflict) || errors.Is(err, minecraft.ErrInstanceSettingsLocked) || errors.Is(err, minecraft.ErrInstanceSettingsReadOnly) {
			return nil, huma.Error409Conflict(err.Error())
		}
		return nil, huma.Error400BadRequest(err.Error())
	})

	huma.Get(api, "/api/v1/instance/runtime", func(ctx context.Context, input *struct{}) (*runtimeOutput, error) {
		manager.Refresh(ctx)
		return &runtimeOutput{Body: manager.Runtime()}, nil
	})

	huma.Get(api, "/api/v1/instance/logs", func(ctx context.Context, input *logsInput) (*logsOutput, error) {
		return &logsOutput{Body: manager.Logs(input.After)}, nil
	})

	huma.Get(api, "/api/v1/configuration", func(ctx context.Context, input *struct{}) (*serverSettingsOutput, error) {
		settings, err := manager.ServerSettings()
		if err != nil {
			return nil, huma.Error500InternalServerError("read server settings", err)
		}
		return &serverSettingsOutput{Body: settings}, nil
	})

	huma.Put(api, "/api/v1/configuration", func(ctx context.Context, input *serverSettingsInput) (*serverSettingsOutput, error) {
		if input.Body.Raw != nil && input.Body.Properties != nil {
			return nil, huma.Error400BadRequest("send either raw or properties, not both")
		}
		var settings minecraft.ServerSettings
		var err error
		if input.Body.Raw != nil {
			settings, err = manager.ReplaceServerProperties(*input.Body.Raw, input.Body.Revision)
		} else {
			settings, err = manager.UpdateServerSettings(input.Body.Properties, input.Body.Revision)
		}
		if err == nil {
			return &serverSettingsOutput{Body: settings}, nil
		}
		if errors.Is(err, minecraft.ErrServerPropertiesNotFound) {
			return nil, huma.Error409Conflict(err.Error())
		}
		if errors.Is(err, minecraft.ErrServerSettingsConflict) {
			return nil, huma.Error409Conflict(err.Error())
		}
		var validationErr *minecraft.ServerSettingsValidationError
		if errors.As(err, &validationErr) {
			return nil, huma.Error400BadRequest(err.Error())
		}
		return nil, huma.Error500InternalServerError("save server settings", err)
	})
	huma.Post(api, "/api/v1/setup/eula", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		if err := manager.AcceptEULA(); err != nil {
			return nil, huma.Error500InternalServerError("accept Minecraft EULA", err)
		}
		return message("Minecraft EULA accepted"), nil
	})

	huma.Post(api, "/api/v1/instance/start", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		manager.Refresh(ctx)
		if err := manager.Start(); err != nil {
			return nil, huma.Error409Conflict(err.Error())
		}
		return message("server start requested"), nil
	})

	huma.Post(api, "/api/v1/instance/stop", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		if err := manager.Stop(ctx); err != nil {
			return nil, huma.Error409Conflict(err.Error())
		}
		return message("server stop requested"), nil
	})

	huma.Post(api, "/api/v1/instance/command", func(ctx context.Context, input *commandInput) (*actionOutput, error) {
		if err := manager.SendCommand(ctx, input.Body.Command); err != nil {
			return nil, huma.Error409Conflict(err.Error())
		}
		return message("command sent"), nil
	})

	dist, err := webassets.Dist()
	if err != nil {
		return nil, fmt.Errorf("open embedded frontend: %w", err)
	}
	router.Handle("/*", spaHandler(dist))
	return router, nil
}

func javaAPIError(err error, action string) error {
	var validationErr *runtimejava.ValidationError
	if errors.As(err, &validationErr) {
		return huma.Error400BadRequest(validationErr.Error())
	}
	if errors.Is(err, runtimejava.ErrInstallLocked) {
		return huma.Error409Conflict("another Java runtime installation is already in progress")
	}
	if errors.Is(err, runtimejava.ErrManagedSlotConflict) {
		return huma.Error409Conflict("the managed Java slot cannot be updated safely")
	}
	var externalErr *runtimejava.ExternalError
	var integrityErr *runtimejava.IntegrityError
	if errors.As(err, &externalErr) || errors.As(err, &integrityErr) {
		return huma.NewError(http.StatusBadGateway, action+" failed because the runtime provider returned an invalid or unavailable response")
	}
	return huma.Error500InternalServerError(action)
}

func requestSafety(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" {
				originURL, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(originURL.Host, r.Host) {
					http.Error(w, "cross-origin requests are not allowed", http.StatusForbidden)
					return
				}
			}
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, 2*1024*1024)
		}
		next.ServeHTTP(w, r)
	})
}

func message(text string) *actionOutput {
	output := &actionOutput{}
	output.Body.Message = text
	return output
}

func spaHandler(files fs.FS) http.Handler {
	server := http.FileServer(http.FS(files))
	index, indexErr := fs.ReadFile(files, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}

		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "." && name != "" {
			if info, err := fs.Stat(files, name); err == nil && !info.IsDir() {
				server.ServeHTTP(w, r)
				return
			}
		}
		if strings.HasPrefix(name, "assets/") || strings.HasPrefix(name, "_app/") {
			http.NotFound(w, r)
			return
		}

		if indexErr != nil {
			http.Error(w, "embedded frontend is unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if r.Method == http.MethodGet {
			_, _ = w.Write(index)
		}
	})
}
