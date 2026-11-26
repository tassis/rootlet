package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tassis/rootlet/internal/lifecycle"
	managedprovider "github.com/tassis/rootlet/internal/provider/minecraft/managed"
)

func TestMinecraftExternalMethodsKeepGameAndLicenseRulesWithoutDirectJava(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix sh/cat processes")
	}
	for _, family := range []string{"script", "exec"} {
		t.Run(family, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "run.sh"), []byte("#!/bin/sh\nexec cat\n"), 0700); err != nil {
				t.Fatal(err)
			}
			manager, err := newTestManager(root)
			if err != nil {
				t.Fatal(err)
			}
			manager.Game.SetManagedAcquirer(&managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(appRoundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("external deployment queried an installation/catalog provider")
				return nil, nil
			}))})
			handler, err := New(manager, "test")
			if err != nil {
				t.Fatal(err)
			}
			process := map[string]any{"family": family, "stop": map[string]any{"method": "kill", "command": nil, "timeoutSeconds": nil}}
			if family == "script" {
				process["script"] = map[string]any{"unix": "run.sh", "windows": nil, "args": []string{}}
			} else {
				process["exec"] = map[string]any{"command": "cat", "args": []string{}}
			}
			draft := map[string]any{"kind": "minecraft-java", "name": "Minecraft wrapper", "setup": map[string]any{"mode": "external", "external": map[string]any{}}, "config": map[string]any{"platform": "vanilla"}, "process": process}
			response := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "guided", "draft": draft})
			if response.Code != http.StatusOK {
				t.Fatalf("Minecraft %s bootstrap = %d/%s", family, response.Code, response.Body.String())
			}
			var saved struct {
				Configuration lifecycle.ConfigurationSnapshot `json:"configuration"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Configuration.Definition.Kind != "minecraft-java" || saved.Configuration.Definition.Process.Family != family || saved.Configuration.Local.Java != nil {
				t.Fatalf("game was inferred from process or direct Java required: %#v", saved.Configuration)
			}
			blocked := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/start", nil)
			if blocked.Code != http.StatusConflict {
				t.Fatalf("Minecraft license rule disappeared: %d/%s", blocked.Code, blocked.Body.String())
			}
			unstarted, err := manager.Configuration()
			if err != nil || unstarted.IdentityLocked {
				t.Fatalf("a denied pre-execution Start locked the draft: %#v/%v", unstarted, err)
			}
			accepted := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/actions", map[string]any{"action": "accept-eula"})
			if accepted.Code != http.StatusOK {
				t.Fatal(accepted.Body.String())
			}
			started := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/start", nil)
			if started.Code != http.StatusOK || manager.Runtime().PID == 0 {
				t.Fatalf("external Minecraft %s launch = %d/%s", family, started.Code, started.Body.String())
			}
			t.Cleanup(func() { performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/stop", nil) })
			current, err := manager.Configuration()
			if err != nil || !current.IdentityLocked || current.Definition.Kind != "minecraft-java" {
				t.Fatalf("execution boundary/game identity lost: %#v/%v", current, err)
			}
		})
	}
}
