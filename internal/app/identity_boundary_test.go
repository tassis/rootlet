package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tassis/rootlet/internal/lifecycle"
)

func TestUnusedInstanceCanChangeWorkloadAndFirstExecutionLocksIdentity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the local cat executable")
	}
	manager, err := newTestManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	initial := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "upload", "content": testExternalManifest("cat")})
	if initial.Code != http.StatusOK {
		t.Fatal(initial.Body.String())
	}
	var saved struct {
		Configuration lifecycle.ConfigurationSnapshot `json:"configuration"`
	}
	if err := json.Unmarshal(initial.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	revision := *saved.Configuration.Revision
	draft := map[string]any{"kind": "generic-server", "name": "Changed before setup", "config": map[string]any{}, "setup": map[string]any{"mode": "external", "external": map[string]any{}}, "process": map[string]any{"family": "exec", "exec": map[string]any{"command": "cat", "args": []string{}}, "stop": map[string]any{"method": "kill", "command": nil, "timeoutSeconds": nil}}}
	// A different registered kind is legal until setup or execution is used.
	draft["kind"] = "generic-java"
	changed := performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/draft", map[string]any{"revision": revision, "draft": draft})
	if changed.Code != http.StatusOK {
		t.Fatalf("unused workload update = %d/%s", changed.Code, changed.Body.String())
	}
	if err := json.Unmarshal(changed.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Configuration.IdentityLocked || saved.Configuration.Definition.Kind != "generic-java" {
		t.Fatal("creation locked identity")
	}
	stale := performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/draft", map[string]any{"revision": revision, "draft": draft})
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale draft update = %d/%s", stale.Code, stale.Body.String())
	}
	prepared := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/prepare", nil)
	if prepared.Code != http.StatusOK {
		t.Fatal(prepared.Body.String())
	}
	if config, err := manager.Configuration(); err != nil || config.IdentityLocked {
		t.Fatalf("external no-op setup locked identity: %#v/%v", config, err)
	}
	started := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/start", nil)
	if started.Code != http.StatusOK {
		t.Fatal(started.Body.String())
	}
	t.Cleanup(func() { performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/stop", nil) })
	config, err := manager.Configuration()
	if err != nil || !config.IdentityLocked {
		t.Fatalf("first execution did not lock: %#v/%v", config, err)
	}
	locked := performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/draft", map[string]any{"revision": *config.Revision, "draft": draft})
	if locked.Code != http.StatusConflict {
		t.Fatalf("used identity update = %d/%s", locked.Code, locked.Body.String())
	}
}

func TestFailedHookSetupLocksIdentityBeforeSideEffects(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix hook")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "setup.sh"), []byte("#!/bin/sh\nprintf touched > setup-attempted\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	manager, err := newTestManager(root)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	manifest := strings.Replace(testExternalManifest("cat"), "mode=\"external\"", "mode=\"hook\"\nunix=\"setup.sh\"\nargs=[]\ntimeout_seconds=10", 1)
	response := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "upload", "content": manifest})
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	response = performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/prepare", nil)
	if response.Code == http.StatusOK {
		t.Fatal("failing hook reported success")
	}
	if _, err := os.Stat(filepath.Join(root, "setup-attempted")); err != nil {
		t.Fatal("hook did not run", err)
	}
	config, err := manager.Configuration()
	if err != nil || !config.IdentityLocked {
		t.Fatalf("failed setup unlocked identity: %#v/%v", config, err)
	}
	config.Definition.Kind = "generic-java"
	response = performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/configuration", publicConfigurationUpdate(config))
	if response.Code != http.StatusConflict {
		t.Fatalf("failed-setup kind update = %d/%s", response.Code, response.Body.String())
	}
	config, err = manager.Configuration()
	if err != nil {
		t.Fatal(err)
	}
	name := "Runtime fields remain editable"
	config.Definition.Name = &name
	response = performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/configuration", publicConfigurationUpdate(config))
	if response.Code != http.StatusOK {
		t.Fatalf("locked runtime edit = %d/%s", response.Code, response.Body.String())
	}
	config, err = manager.Configuration()
	if err != nil {
		t.Fatal(err)
	}
	forged := publicConfigurationUpdate(config)
	forged["local"].(map[string]any)["identityLocked"] = false
	response = performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/configuration", forged)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("client lock override = %d/%s", response.Code, response.Body.String())
	}
	after, err := manager.Configuration()
	if err != nil || !after.IdentityLocked || *after.Revision != *config.Revision {
		t.Fatal("client changed identity authority", err)
	}
}

func TestDefiniteExecFailureDoesNotLockUnusedInstance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix invalid executable")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "invalid-server"), []byte("not an executable format"), 0700); err != nil {
		t.Fatal(err)
	}
	manager, err := newTestManager(root)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	response := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "upload", "content": testExternalManifest("bin/invalid-server")})
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	response = performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/start", nil)
	if response.Code == http.StatusOK {
		t.Fatal("invalid executable started")
	}
	config, err := manager.Configuration()
	if err != nil || config.IdentityLocked {
		t.Fatalf("unexecuted launch locked identity: %#v/%v", config, err)
	}
}
