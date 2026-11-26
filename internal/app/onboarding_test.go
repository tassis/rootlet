package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tassis/rootlet/internal/provider"
	game "github.com/tassis/rootlet/internal/provider/minecraft"
	managedprovider "github.com/tassis/rootlet/internal/provider/minecraft/managed"
)

func TestGuidedInitializationValidatesParametersAndCommitsOnlyOnce(t *testing.T) {
	for _, kind := range []string{"generic-server", game.DriverID} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			manager, err := newTestManager(root)
			if err != nil {
				t.Fatal(err)
			}
			manager.Game.SetManagedAcquirer(&managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(appRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				if request.URL.Host != "piston-meta.mojang.com" {
					t.Fatalf("describe or bootstrap attempted installation: %s", request.URL)
				}
				return appResponse(http.StatusOK, "application/json", `{"latest":{"release":"1.21.4"},"versions":[{"id":"1.21.4","type":"release"}]}`), nil
			}))})
			handler, err := New(manager, "test")
			if err != nil {
				t.Fatal(err)
			}
			draft := map[string]any{"kind": kind, "config": map[string]any{}}
			if kind == game.DriverID {
				draft["config"] = map[string]any{"platform": "vanilla", "version": "1.21.4"}
			}
			// Game configuration first is legal. No page order is encoded by HTTP.
			description := performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/describe", draft)
			if description.Code != http.StatusOK || !strings.Contains(description.Body.String(), `"canSubmit":false`) {
				t.Fatalf("partial description = %d/%s", description.Code, description.Body.String())
			}
			rejected := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "guided", "draft": draft})
			if rejected.Code != http.StatusBadRequest {
				t.Fatalf("incomplete bootstrap = %d/%s", rejected.Code, rejected.Body.String())
			}
			if _, err := os.Stat(filepath.Join(root, ".rootlet", "instance.json")); !os.IsNotExist(err) {
				t.Fatalf("incomplete submit wrote local authority: %v", err)
			}
			if kind == game.DriverID {
				draft["setup"] = map[string]any{"mode": "managed", "managed": map[string]any{"installer": nil}}
				draft["process"] = map[string]any{"family": "java", "java": map[string]any{"minimumVersion": nil, "initialHeap": "1G", "maximumHeap": "2G", "jvmArgs": []string{}, "args": []string{"nogui"}}}
			} else {
				draft["setup"] = map[string]any{"mode": "external", "external": map[string]any{}}
				draft["process"] = map[string]any{"family": "exec", "exec": map[string]any{"command": "do-not-execute", "args": []string{}}, "stop": map[string]any{"method": "kill", "command": nil, "timeoutSeconds": nil}}
			}
			description = performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/describe", draft)
			if description.Code != http.StatusOK || !strings.Contains(description.Body.String(), `"canSubmit":true`) {
				t.Fatalf("complete description = %d/%s", description.Code, description.Body.String())
			}
			// A client cannot supply private authority, even on first initialization.
			draft["providerState"] = map[string]any{"completed": true}
			forged := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "guided", "draft": draft})
			if forged.Code != http.StatusBadRequest {
				t.Fatalf("forged bootstrap = %d/%s", forged.Code, forged.Body.String())
			}
			delete(draft, "providerState")
			committed := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "guided", "draft": draft})
			if committed.Code != http.StatusOK || strings.Contains(committed.Body.String(), "providerState") || strings.Contains(committed.Body.String(), "providerArtifact") {
				t.Fatalf("guided bootstrap = %d/%s", committed.Code, committed.Body.String())
			}
			before, err := os.ReadFile(filepath.Join(root, ".rootlet", "instance.json"))
			if err != nil {
				t.Fatal(err)
			}
			if runtime := manager.Runtime(); runtime.Status != "offline" || runtime.PID != 0 {
				t.Fatalf("initialization launched a process: %#v", runtime)
			}
			repeated := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "guided", "draft": draft})
			if repeated.Code != http.StatusConflict {
				t.Fatalf("repeated bootstrap = %d/%s", repeated.Code, repeated.Body.String())
			}
			after, err := os.ReadFile(filepath.Join(root, ".rootlet", "instance.json"))
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("repeated bootstrap modified authority: %v", err)
			}
		})
	}
}

func TestProviderActionsUseStoredKindAndRejectUnpublishedOperations(t *testing.T) {
	for _, kind := range []string{"generic-server", game.DriverID} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			manager, err := newTestManager(root)
			if err != nil {
				t.Fatal(err)
			}
			handler, err := New(manager, "test")
			if err != nil {
				t.Fatal(err)
			}
			if kind == game.DriverID {
				writeLocalJavaInstance(t, root, "auto", 21)
			} else {
				result := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "upload", "content": testExternalManifest("do-not-run")})
				if result.Code != http.StatusOK {
					t.Fatal(result.Body.String())
				}
			}
			for _, action := range []string{"reset", "cleanup", "switch-platform", "AcceptEULA", "accept-eula"} {
				body := map[string]any{"action": action}
				if action == "accept-eula" {
					body["params"] = map[string]any{"kind": game.DriverID, "url": "https://secret.invalid"}
				}
				result := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/actions", body)
				if result.Code != http.StatusBadRequest && result.Code != http.StatusConflict {
					t.Fatalf("unpublished action %s = %d/%s", action, result.Code, result.Body.String())
				}
			}
			if _, err := os.Stat(filepath.Join(root, "eula.txt")); !os.IsNotExist(err) {
				t.Fatalf("rejected action wrote EULA: %v", err)
			}
			for _, path := range []string{"/api/v1/minecraft/versions", "/api/v1/configuration", "/api/v1/setup/eula"} {
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				if response.Code != http.StatusNotFound || strings.Contains(response.Header().Get("Content-Type"), "text/html") {
					t.Fatalf("removed route %s = %d/%s", path, response.Code, response.Body.String())
				}
			}
		})
	}
}

func TestDescribeRejectsUnknownKindWithoutAdoption(t *testing.T) {
	manager, err := newTestManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	response := performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/describe", map[string]any{"kind": "unknown-game"})
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unknown kind = %d/%s", response.Code, response.Body.String())
	}
	response = performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/describe", map[string]any{"kind": "generic-server"})
	var description provider.OnboardingDescription
	if err := json.Unmarshal(response.Body.Bytes(), &description); err != nil || response.Code != http.StatusOK || description.CanSubmit || len(description.MissingParameters) == 0 {
		t.Fatalf("missing parameters = %d/%s (%v)", response.Code, response.Body.String(), err)
	}
	response = performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/describe", map[string]any{"kind": game.DriverID, "setup": nil, "process": nil, "config": nil})
	if err := json.Unmarshal(response.Body.Bytes(), &description); err != nil || response.Code != http.StatusOK || description.CanSubmit || len(description.MissingParameters) == 0 {
		t.Fatalf("null partial parameters = %d/%s (%v)", response.Code, response.Body.String(), err)
	}
}
