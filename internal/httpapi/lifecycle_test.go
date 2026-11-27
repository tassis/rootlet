package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

// This fixture deliberately fails fresh RCON observation: an offline server
// must still reach its normal Start checks instead of requiring RCON first.
type countingRuntimeServices struct {
	queries     atomic.Int32
	inspections atomic.Int32
	starts      atomic.Int32
}

func (*countingRuntimeServices) Settings() provider.ConsoleSettings {
	return provider.ConsoleSettings{Enabled: true, Password: "fixture", Address: "fixture"}
}
func (c *countingRuntimeServices) Query(context.Context, provider.ConsoleSettings) (provider.ConsoleObservation, error) {
	c.queries.Add(1)
	return provider.ConsoleObservation{}, errors.New("fixture offline")
}
func (*countingRuntimeServices) Execute(context.Context, provider.ConsoleSettings, string) (string, error) {
	return "", nil
}
func (*countingRuntimeServices) RequestStop(context.Context, provider.ConsoleSettings) error {
	return nil
}
func (*countingRuntimeServices) ObserveReply(string, string) (provider.ConsoleObservation, bool) {
	return provider.ConsoleObservation{}, false
}
func (*countingRuntimeServices) Close() error { return nil }
func (c *countingRuntimeServices) CheckStart() error {
	c.starts.Add(1)
	return errors.New("fixture launch denied")
}
func (c *countingRuntimeServices) Inspect() provider.Inspection {
	c.inspections.Add(1)
	return provider.Inspection{MaxPlayers: 12}
}
func (*countingRuntimeServices) JavaMajor(server.Definition, server.LocalState) (*int, error) {
	return nil, nil
}
func (*countingRuntimeServices) Stage(context.Context, provider.StageRequest) (provider.StageResult, error) {
	return provider.StageResult{}, nil
}

func TestRuntimeHTTPReadsArePureAndActionsHaveOneFreshPreflight(t *testing.T) {
	root := t.TempDir()
	store, err := serverstate.New(root)
	if err != nil {
		t.Fatal(err)
	}
	configuration := serverconfig.NewService(store)
	if _, err := configuration.Bootstrap(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"cat\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"}); err != nil {
		t.Fatal(err)
	}
	services := &countingRuntimeServices{}
	manager, err := lifecycle.New(root, lifecycle.Dependencies{Store: store, Configuration: configuration, Game: provider.Services{Kind: "generic-server", Console: services, Launch: services}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.StopObserver(ctx); err != nil {
			t.Error(err)
		}
	})
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("runtime fixture", "test"))
	registerLifecycleRoutes(api, manager)
	request := func(method, path string) int {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, path, nil))
		return response.Code
	}
	for range 20 {
		if status := request(http.MethodGet, "/api/v1/instance/runtime"); status != 200 {
			t.Fatalf("runtime status = %d", status)
		}
		if status := request(http.MethodGet, "/api/v1/instance/logs"); status != 200 {
			t.Fatalf("logs status = %d", status)
		}
	}
	if services.queries.Load() != 0 || services.inspections.Load() != 0 {
		t.Fatal("GET performed external observation or Inspect")
	}
	if status := request(http.MethodPost, "/api/v1/instance/prepare"); status != 200 || services.queries.Load() != 1 {
		t.Fatalf("prepare status=%d queries=%d", status, services.queries.Load())
	}
	if status := request(http.MethodPost, "/api/v1/instance/start"); status == 200 || services.queries.Load() != 2 || services.starts.Load() != 1 {
		t.Fatalf("start status=%d queries=%d launchChecks=%d", status, services.queries.Load(), services.starts.Load())
	}
	if manager.Runtime().PID != 0 {
		t.Fatal("fixture unexpectedly launched a process")
	}
	if status := request(http.MethodGet, "/api/v1/instance/runtime"); status != 200 || services.queries.Load() != 2 {
		t.Fatal("runtime GET regained a side-effect after action failure")
	}
}
