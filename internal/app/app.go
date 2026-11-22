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
	"github.com/tassis/rootlet/internal/minecraft"
	webassets "github.com/tassis/rootlet/web"
)

type overviewOutput struct {
	Body minecraft.OverviewSnapshot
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

type healthOutput struct {
	Body struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
}

func New(manager *minecraft.Manager, version string) (http.Handler, error) {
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

	huma.Get(api, "/api/v1/overview", func(ctx context.Context, input *struct{}) (*overviewOutput, error) {
		return &overviewOutput{Body: manager.Overview()}, nil
	})

	huma.Get(api, "/api/v1/runtime", func(ctx context.Context, input *struct{}) (*runtimeOutput, error) {
		manager.Refresh(ctx)
		return &runtimeOutput{Body: manager.Runtime()}, nil
	})

	huma.Get(api, "/api/v1/server/logs", func(ctx context.Context, input *logsInput) (*logsOutput, error) {
		return &logsOutput{Body: manager.Logs(input.After)}, nil
	})

	huma.Get(api, "/api/v1/server/settings", func(ctx context.Context, input *struct{}) (*serverSettingsOutput, error) {
		settings, err := manager.ServerSettings()
		if err != nil {
			return nil, huma.Error500InternalServerError("read server settings", err)
		}
		return &serverSettingsOutput{Body: settings}, nil
	})

	huma.Put(api, "/api/v1/server/settings", func(ctx context.Context, input *serverSettingsInput) (*serverSettingsOutput, error) {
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

	huma.Post(api, "/api/v1/server/start", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		manager.Refresh(ctx)
		if err := manager.Start(); err != nil {
			return nil, huma.Error409Conflict(err.Error())
		}
		return message("server start requested"), nil
	})

	huma.Post(api, "/api/v1/server/stop", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		if err := manager.Stop(ctx); err != nil {
			return nil, huma.Error409Conflict(err.Error())
		}
		return message("server stop requested"), nil
	})

	huma.Post(api, "/api/v1/server/command", func(ctx context.Context, input *commandInput) (*actionOutput, error) {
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
