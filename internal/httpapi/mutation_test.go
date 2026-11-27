package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/provider"
	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	rootsettings "github.com/tassis/rootlet/internal/settings"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

const mutationManifest = "schema_version=1\nname=\"before\"\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"fixture-command\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"

func mutationFixture(t *testing.T, services provider.Services) (*lifecycle.Manager, ProviderDependencies, *rootsettings.Store) {
	t.Helper()
	root := t.TempDir()
	store, err := serverstate.New(root)
	if err != nil {
		t.Fatal(err)
	}
	configuration := serverconfig.NewService(store)
	services.Kind = "generic-server"
	manager, err := lifecycle.New(root, lifecycle.Dependencies{Store: store, Configuration: configuration, Game: services})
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
	settings, err := rootsettings.New(root)
	if err != nil {
		t.Fatal(err)
	}
	dependencies := ProviderDependencies{Configuration: configuration, Codecs: server.GenericCodecs,
		Services: func(kind string) (provider.Services, bool) { return services, kind == "generic-server" },
		Wizards:  func(kind string) (provider.Wizard, bool) { return provider.GenericWizard{}, kind == "generic-server" },
	}
	return manager, dependencies, settings
}

func mutationRouter(register func(huma.API)) http.Handler {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("mutation fixture", "test"))
	register(api)
	return router
}

func mutationRequest(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(method, path, strings.NewReader(string(data)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

type mutationProjection struct {
	entered chan struct{}
	release <-chan struct{}
}

func (*mutationProjection) Identity(server.Definition) provider.IdentityView {
	return provider.IdentityView{}
}
func (v *mutationProjection) PublicConfig(server.DefinitionSnapshot) (json.RawMessage, error) {
	v.entered <- struct{}{}
	<-v.release
	return nil, errors.New("fixture public projection failed after commit")
}

func TestMutationHTTPNotifiesBeforePostCommitProjectionFailure(t *testing.T) {
	for _, operation := range []string{"bootstrap", "configuration", "draft"} {
		t.Run(operation, func(t *testing.T) {
			release := make(chan struct{})
			var releaseOnce sync.Once
			finish := func() { releaseOnce.Do(func() { close(release) }) }
			defer finish()
			view := &mutationProjection{entered: make(chan struct{}, 1), release: release}
			manager, dependencies, _ := mutationFixture(t, provider.Services{DefinitionView: view})
			var saved lifecycle.ConfigurationSnapshot
			if operation != "bootstrap" {
				result, err := manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: mutationManifest})
				if err != nil {
					t.Fatal(err)
				}
				saved = result.Configuration
			}
			handler := mutationRouter(func(api huma.API) {
				registerOnboarding(api, dependencies)
				registerInstanceRoutes(api, manager, dependencies)
				configureLifecycleOpenAPI(api.OpenAPI())
			})
			sub := manager.SubscribeUpdates()
			defer sub.Close()
			name := "committed"
			var body any
			method, path := http.MethodPut, "/api/v1/instance/configuration"
			switch operation {
			case "bootstrap":
				method, path = http.MethodPost, "/api/v1/instance/bootstrap"
				body = map[string]any{"source": "upload", "content": strings.Replace(mutationManifest, `name="before"`, `name="committed"`, 1)}
			case "configuration":
				definition := *saved.Definition
				definition.Name = &name
				body = lifecycle.ConfigurationUpdate{ExpectedExists: true, Revision: saved.Revision, Definition: definition, Local: lifecycle.RuntimeConfiguration{Java: saved.Local.Java, Setup: saved.Local.Setup}}
			case "draft":
				definition := *saved.Definition
				body = map[string]any{"revision": *saved.Revision, "draft": provider.OnboardingDraft{Kind: definition.Kind, Name: &name, Config: definition.Config, Setup: &definition.Setup, Process: &definition.Process}}
				path = "/api/v1/instance/draft"
			}
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(method, path, strings.NewReader(string(data)))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); handler.ServeHTTP(response, request) }()
			select {
			case <-view.entered:
			case <-done:
				t.Fatalf("operation ended before projection gate: status=%d body=%s", response.Code, response.Body)
			case <-time.After(3 * time.Second):
				t.Fatal("operation did not reach projection")
			}
			if notice, ok := sub.Take(); !ok || !slices.Contains(notice.Domains, "instance") {
				t.Fatal("durable mutation was not notified before response projection")
			}
			current, err := manager.Configuration()
			if err != nil || current.Definition == nil || current.Definition.Name == nil || *current.Definition.Name != name {
				t.Fatal("projection gate did not follow a real persisted change")
			}
			finish()
			<-done
			if response.Code != 500 {
				t.Fatalf("projection failure was misreported as success: %d %s", response.Code, response.Body)
			}
			if _, ok := sub.Take(); ok {
				t.Fatal("HTTP handler duplicated the Manager's mutation notification")
			}
		})
	}
}

type mutationProvider struct {
	failure  error
	response json.RawMessage
	wrote    bool
	calls    int
}

func (*mutationProvider) ReadSettings(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"revision":"fixture"}`), nil
}
func (p *mutationProvider) UpdateSettings(context.Context, json.RawMessage) (json.RawMessage, error) {
	p.calls++
	p.wrote = p.failure == nil || !isRejectedProviderFixture(p.failure)
	return p.response, p.failure
}
func (p *mutationProvider) Invoke(context.Context, string, json.RawMessage) (provider.ActionResult, error) {
	p.calls++
	p.wrote = p.failure == nil || !isRejectedProviderFixture(p.failure)
	return provider.ActionResult{Message: "fixture saved"}, p.failure
}
func isRejectedProviderFixture(err error) bool {
	var problem *server.Problem
	return errors.As(err, &problem) && (problem.Category == server.ProblemInvalid || problem.Category == server.ProblemConflict)
}

func TestMutationHTTPProviderCallbacksAndUncertainErrors(t *testing.T) {
	for _, operation := range []string{"settings", "action"} {
		for _, result := range []string{"success", "invalid", "conflict", "post-write-error", "projection-error", "missing-capability"} {
			if operation == "action" && result == "projection-error" {
				continue
			}
			t.Run(operation+"/"+result, func(t *testing.T) {
				service := &mutationProvider{response: json.RawMessage(`{"revision":"saved"}`)}
				status, notify := 200, true
				switch result {
				case "invalid":
					service.failure = &server.Problem{Category: server.ProblemInvalid, Message: "fixture invalid"}
					status, notify = 400, false
				case "conflict":
					service.failure = &server.Problem{Category: server.ProblemConflict, Message: "fixture conflict"}
					status, notify = 409, false
				case "post-write-error":
					service.failure = errors.New("fixture saved but reread failed")
					status = 500
				case "projection-error":
					service.response = json.RawMessage(`[]`)
					status = 500
				case "missing-capability":
					status, notify = 409, false
				}
				services := provider.Services{}
				if result != "missing-capability" {
					services.Settings, services.Actions = service, service
				}
				manager, dependencies, _ := mutationFixture(t, services)
				if _, err := manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: mutationManifest}); err != nil {
					t.Fatal(err)
				}
				callbackCount := 0
				changed := func() { callbackCount++; manager.InvalidateInstance() }
				handler := mutationRouter(func(api huma.API) {
					registerProviderSettings(api, dependencies, changed)
					registerProviderActions(api, dependencies, changed)
				})
				sub := manager.SubscribeUpdates()
				defer sub.Close()
				method, path, body := http.MethodPut, "/api/v1/instance/provider", any(map[string]any{"revision": "fixture", "values": map[string]string{"motd": "changed"}})
				if operation == "action" {
					method, path, body = http.MethodPost, "/api/v1/instance/actions", map[string]any{"action": "fixture-change"}
				}
				response := mutationRequest(t, handler, method, path, body)
				if response.Code != status {
					t.Fatalf("status=%d body=%s", response.Code, response.Body)
				}
				notice, ok := sub.Take()
				if ok != notify || (ok && !slices.Equal(notice.Domains, []string{"instance"})) || callbackCount != boolCount(notify) {
					t.Fatalf("notification=%+v present=%v callbacks=%d", notice, ok, callbackCount)
				}
				if result == "missing-capability" && service.calls != 0 {
					t.Fatal("missing capability invoked a mutating helper")
				}
				if notify && !service.wrote {
					t.Fatal("fixture did not exercise its post-write boundary")
				}
				_ = mutationRequest(t, handler, http.MethodGet, "/api/v1/instance/provider", nil)
				if _, ok := sub.Take(); ok {
					t.Fatal("provider GET caused a notification loop")
				}
			})
		}
	}
}

func boolCount(value bool) int {
	if value {
		return 1
	}
	return 0
}

type mutationJava struct {
	failure   error
	activated bool
}

func (j *mutationJava) Inventory(context.Context) (runtimejava.Inventory, error) {
	return runtimejava.Inventory{}, nil
}
func (*mutationJava) Available(context.Context) (runtimejava.Catalog, error) {
	return runtimejava.Catalog{}, nil
}
func (j *mutationJava) Install(context.Context, int) (runtimejava.Descriptor, error) {
	var invalid *runtimejava.ValidationError
	j.activated = !errors.As(j.failure, &invalid) && !errors.Is(j.failure, runtimejava.ErrInstallLocked) && !errors.Is(j.failure, runtimejava.ErrManagedSlotConflict)
	return runtimejava.Descriptor{ID: "managed:fixture", Valid: true}, j.failure
}

func TestMutationHTTPJavaInstallInvalidation(t *testing.T) {
	for _, result := range []string{"success", "invalid", "locked", "slot-conflict", "post-activation-error"} {
		t.Run(result, func(t *testing.T) {
			service := &mutationJava{}
			status, notify := 200, true
			switch result {
			case "invalid":
				service.failure = &runtimejava.ValidationError{Message: "fixture invalid"}
				status, notify = 400, false
			case "locked":
				service.failure = runtimejava.ErrInstallLocked
				status, notify = 409, false
			case "slot-conflict":
				service.failure = runtimejava.ErrManagedSlotConflict
				status, notify = 409, false
			case "post-activation-error":
				service.failure = errors.New("fixture activation committed but descriptor failed")
				status = 500
			}
			manager, _, _ := mutationFixture(t, provider.Services{})
			handler := mutationRouter(func(api huma.API) { registerJavaRoutes(api, service, manager.InvalidateInstance) })
			sub := manager.SubscribeUpdates()
			defer sub.Close()
			response := mutationRequest(t, handler, http.MethodPost, "/api/v1/java/install", map[string]int{"major": 21})
			if response.Code != status {
				t.Fatalf("status=%d body=%s", response.Code, response.Body)
			}
			if notice, ok := sub.Take(); ok != notify || (ok && !slices.Equal(notice.Domains, []string{"instance"})) {
				t.Fatalf("notification=%+v present=%v", notice, ok)
			}
			if service.activated != notify {
				t.Fatal("Java activation fixture did not match the expected mutation boundary")
			}
			_ = mutationRequest(t, handler, http.MethodGet, "/api/v1/java/inventory", nil)
			_ = mutationRequest(t, handler, http.MethodGet, "/api/v1/java/catalog", nil)
			if _, ok := sub.Take(); ok {
				t.Fatal("Java reads created mutation events")
			}
		})
	}
}

type mutationSettingsStore struct {
	document rootsettings.Document
	failure  error
}

func (s mutationSettingsStore) Load() (rootsettings.Document, error) { return s.document, nil }
func (s mutationSettingsStore) Update(string, string) (rootsettings.Document, error) {
	return s.document, s.failure
}

func TestMutationSettingsCommitProvenanceOverridesProjectionError(t *testing.T) {
	for _, result := range []string{"success", "unchanged", "validation", "conflict", "post-write-validation", "unknown-error"} {
		t.Run(result, func(t *testing.T) {
			before, after := strings.Repeat("a", 64), strings.Repeat("b", 64)
			store := mutationSettingsStore{document: rootsettings.Document{Revision: after}}
			notify := true
			switch result {
			case "unchanged":
				store.document.Revision = before
				notify = false
			case "validation":
				store.document.Revision = ""
				store.failure = &rootsettings.ValidationError{}
				notify = false
			case "conflict":
				store.document.Revision = ""
				store.failure = rootsettings.ErrConflict
				notify = false
			case "post-write-validation":
				store.failure = &rootsettings.ValidationError{}
			case "unknown-error":
				store.document.Revision = ""
				store.failure = errors.New("fixture result unknown")
			}
			calls := 0
			handler := &applicationSettingsHandler{store: store, changed: func() { calls++ }}
			input := &applicationSettingsInput{}
			input.Body.Revision = before
			response, err := handler.update(context.Background(), input)
			if calls != boolCount(notify) {
				t.Fatalf("callbacks=%d want=%d", calls, boolCount(notify))
			}
			if store.failure != nil && (err == nil || response != nil) {
				t.Fatal("post-write provenance was incorrectly returned as success data")
			}
			if result == "post-write-validation" {
				var status huma.StatusError
				if !errors.As(err, &status) || status.GetStatus() != 400 {
					t.Fatal("original projection failure status was changed")
				}
			}
		})
	}
}

func TestMutationHTTPRealApplicationSettingsRevision(t *testing.T) {
	manager, _, store := mutationFixture(t, provider.Services{})
	initial, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	handler := mutationRouter(func(api huma.API) { registerApplicationSettings(api, store, manager.InvalidateInstance) })
	sub := manager.SubscribeUpdates()
	defer sub.Close()
	update := map[string]any{"revision": initial.Revision, "java": map[string]string{"managedDirectory": "runtimes/java"}}
	response := mutationRequest(t, handler, http.MethodPut, "/api/v1/settings", update)
	if response.Code != 200 {
		t.Fatalf("settings save status=%d body=%s", response.Code, response.Body)
	}
	if notice, ok := sub.Take(); !ok || !slices.Equal(notice.Domains, []string{"instance"}) {
		t.Fatal("real settings change did not notify")
	}
	if response := mutationRequest(t, handler, http.MethodPut, "/api/v1/settings", update); response.Code != 409 {
		t.Fatal("stale settings revision was accepted")
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("settings conflict generated an event")
	}
	for range 3 {
		_ = mutationRequest(t, handler, http.MethodGet, "/api/v1/settings", nil)
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("settings reads generated events")
	}
}
