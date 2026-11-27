package httpapi

import (
	"context"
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
	"github.com/tassis/rootlet/internal/lifecycle"
	rootsettings "github.com/tassis/rootlet/internal/settings"
	webassets "github.com/tassis/rootlet/web"
)

func init() {
	defaultNewError := huma.NewError
	huma.NewError = func(status int, message string, errs ...error) huma.StatusError {
		if status == http.StatusUnprocessableEntity {
			status = http.StatusBadRequest
		}
		return defaultNewError(status, message, errs...)
	}
}

type Dependencies struct {
	Lifecycle *lifecycle.Manager
	Settings  *rootsettings.Store
	Java      JavaRuntimeService
	Provider  ProviderDependencies
}

func NewHandler(dependencies Dependencies, version string) (http.Handler, error) {
	if dependencies.Provider.Configuration == nil || dependencies.Provider.Codecs == nil || dependencies.Provider.Services == nil || dependencies.Provider.Wizards == nil {
		return nil, fmt.Errorf("provider API dependencies are required")
	}
	router := chi.NewRouter()
	router.Use(middleware.RequestID, middleware.RealIP, middleware.Recoverer, requestSafety)
	router.Use(liveResponses(dependencies.Lifecycle))
	api := humachi.New(router, huma.DefaultConfig("Rootlet API", version))
	registerHealth(api, version)
	registerApplicationSettings(api, dependencies.Settings, dependencies.Lifecycle.InvalidateInstance)
	registerJavaRoutes(api, dependencies.Java, dependencies.Lifecycle.InvalidateInstance)
	registerOnboarding(api, dependencies.Provider)
	registerInstanceRoutes(api, dependencies.Lifecycle, dependencies.Provider)
	registerProviderSettings(api, dependencies.Provider, dependencies.Lifecycle.InvalidateInstance)
	registerProviderActions(api, dependencies.Provider, dependencies.Lifecycle.InvalidateInstance)
	registerLifecycleRoutes(api, dependencies.Lifecycle)
	registerEvents(api, dependencies.Lifecycle)
	configureLifecycleOpenAPI(api.OpenAPI())
	dist, err := webassets.Dist()
	if err != nil {
		return nil, fmt.Errorf("open embedded frontend: %w", err)
	}
	router.Handle("/*", spaHandler(dist))
	return router, nil
}

type healthOutput struct {
	Body struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
}

func registerHealth(api huma.API, version string) {
	huma.Get(api, "/api/v1/health", func(context.Context, *struct{}) (*healthOutput, error) {
		output := &healthOutput{}
		output.Body.Status, output.Body.Version = "ok", version
		return output, nil
	})
}

func requestSafety(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" {
				value, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(value.Host, r.Host) {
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

func spaHandler(files fs.FS) http.Handler {
	server := http.FileServer(http.FS(files))
	index, indexErr := fs.ReadFile(files, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || strings.HasPrefix(r.URL.Path, "/api/") {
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
