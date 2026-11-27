package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tassis/rootlet/internal/provider"
	managedprovider "github.com/tassis/rootlet/internal/provider/minecraft/managed"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

const importedHookArgfile = `schema_version=1
name="Imported pack"
kind="minecraft-java"
[setup]
mode="hook"
unix="setup.sh"
windows="setup.cmd"
args=["--label", "A pack"]
timeout_seconds=120
[minecraft-java]
platform="forge"
[process.java]
mode="argfile"
minimum_version=17
initial_heap="2G"
maximum_heap="6G"
unix_args_file="libraries/unix_args.txt"
windows_args_file="libraries/win_args.txt"
jvm_args=["-Dlabel=A pack"]
args=[]
`

func sameImportedDefinition(t *testing.T, first, second any) bool {
	t.Helper()
	decoded := make([]any, 2)
	for index, value := range []any{first, second} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &decoded[index]); err != nil {
			t.Fatal(err)
		}
	}
	return reflect.DeepEqual(decoded[0], decoded[1])
}

func TestImportReviewPreservesCompleteDefinitionWithoutEarlyAdoption(t *testing.T) {
	for _, source := range []string{"root", "upload"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			for _, name := range []string{"setup.sh", "setup.cmd"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte("must not execute"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(root, "instance.toml")
			if source == "root" {
				if err := os.WriteFile(path, []byte(importedHookArgfile), 0600); err != nil {
					t.Fatal(err)
				}
			}
			manager, err := newTestManager(root)
			if err != nil {
				t.Fatal(err)
			}
			handler, err := New(manager, "test")
			if err != nil {
				t.Fatal(err)
			}
			request := map[string]any{"source": source}
			if source == "upload" {
				request["content"] = importedHookArgfile
			}
			response := performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/import", request)
			if response.Code != http.StatusOK {
				t.Fatalf("preview = %d/%s", response.Code, response.Body.String())
			}
			var preview serverstate.ImportPreview
			if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, ".rootlet", "instance.json")); !os.IsNotExist(err) {
				t.Fatalf("preview adopted authority: %v", err)
			}
			if source == "upload" {
				if err := os.WriteFile(path, []byte(testExternalManifest("different-root")), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if preview.Definition.Process.Java.Mode != "argfile" || preview.Definition.Setup.Mode != "hook" || preview.Definition.Process.Stop.Method != "stdin" || *preview.Definition.Process.Stop.Command != "stop" {
				t.Fatalf("preview discarded import parameters/default stop: %#v", preview.Definition)
			}
			data, _ := json.Marshal(preview.Definition)
			var draft map[string]any
			if err := json.Unmarshal(data, &draft); err != nil {
				t.Fatal(err)
			}
			draft["name"], draft["runtimeId"] = "Reviewed import", "auto"
			create := map[string]any{"source": source, "draft": draft}
			if source == "root" {
				create["manifestRevision"] = preview.ManifestRevision
			}
			draft["providerState"] = map[string]any{"completed": true}
			forged := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", create)
			if forged.Code != http.StatusBadRequest {
				t.Fatalf("forged imported authority = %d/%s", forged.Code, forged.Body.String())
			}
			delete(draft, "providerState")
			created := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", create)
			if created.Code != http.StatusOK {
				t.Fatalf("create = %d/%s", created.Code, created.Body.String())
			}
			saved, err := manager.Configuration()
			if err != nil {
				t.Fatal(err)
			}
			name := "Reviewed import"
			preview.Definition.Name = &name
			if !sameImportedDefinition(t, *saved.Definition, preview.Definition) || saved.IdentityLocked {
				got, _ := json.Marshal(saved.Definition)
				want, _ := json.Marshal(preview.Definition)
				t.Fatalf("reviewed definition changed or was used\ngot %s\nwant %s", got, want)
			}
			if saved.Local.Setup.Hook.Fingerprint == "" || saved.Local.Setup.Hook.CompletedFingerprint != nil {
				t.Fatal("hook inputs must be adopted, but not executed")
			}
			if state := manager.Runtime(); state.Status != "offline" || state.PID != 0 {
				t.Fatal("import review started a process")
			}
			if source == "root" {
				bytes, err := os.ReadFile(path)
				if err != nil || string(bytes) != importedHookArgfile {
					t.Fatalf("create changed declaration: %v", err)
				}
			}
			repeated := performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/import", request)
			if repeated.Code != http.StatusConflict {
				t.Fatalf("preview accepted existing authority: %d", repeated.Code)
			}
		})
	}
}

func TestImportPreviewRefusesInvalidSourcesAndDamagedAuthority(t *testing.T) {
	for _, scenario := range []string{"missing", "invalid", "symlink", "damaged"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			manager, err := newTestManager(root)
			if err != nil {
				t.Fatal(err)
			}
			handler, err := New(manager, "test")
			if err != nil {
				t.Fatal(err)
			}
			request := map[string]any{"source": "root"}
			switch scenario {
			case "invalid":
				request = map[string]any{"source": "upload", "content": "not valid TOML ["}
			case "symlink":
				if err := os.WriteFile(filepath.Join(root, "other.toml"), []byte(testExternalManifest("server")), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("other.toml", filepath.Join(root, "instance.toml")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			case "damaged":
				if err := os.MkdirAll(filepath.Join(root, ".rootlet"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, ".rootlet", "instance.json"), []byte("damaged authority"), 0600); err != nil {
					t.Fatal(err)
				}
				request = map[string]any{"source": "upload", "content": testExternalManifest("server")}
			}
			response := performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/import", request)
			if response.Code == http.StatusOK {
				t.Fatalf("unsafe preview succeeded: %s", response.Body.String())
			}
			bytes, err := os.ReadFile(filepath.Join(root, ".rootlet", "instance.json"))
			if scenario == "damaged" {
				if err != nil || string(bytes) != "damaged authority" {
					t.Fatal("preview replaced damaged authority")
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("failed preview created authority")
			}
		})
	}
}

func TestImportedManagedDraftDoesNotRequireLiveCatalogOrReplaceEmptyValues(t *testing.T) {
	root := t.TempDir()
	manager, err := newTestManager(root)
	if err != nil {
		t.Fatal(err)
	}
	catalogCalls := 0
	manager.Game.SetManagedAcquirer(&managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(appRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		catalogCalls++
		if request.URL.Host != "piston-meta.mojang.com" {
			t.Fatalf("review attempted installation: %s", request.URL)
		}
		return nil, errors.New("catalog offline")
	}))})
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	content := "schema_version=1\nkind=\"minecraft-java\"\n[setup]\nmode=\"managed\"\ninstaller=\"installer.jar\"\n[minecraft-java]\nplatform=\"vanilla\"\nversion=\"1.21.1\"\n[process.java]\njvm_args=[]\nargs=[]\n"
	response := performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/import", map[string]any{"source": "upload", "content": content})
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	var preview serverstate.ImportPreview
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(preview.Definition)
	var draft provider.OnboardingDraft
	if err := json.Unmarshal(data, &draft); err != nil {
		t.Fatal(err)
	}
	ordinary := performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/describe", draft)
	if ordinary.Code != http.StatusOK || !strings.Contains(ordinary.Body.String(), `"canSubmit":true`) || catalogCalls != 0 {
		t.Fatal("normal creation must use the embedded catalog without network")
	}
	beforeReview := catalogCalls
	review := performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/describe?declaration=true", draft)
	if review.Code != http.StatusOK || !strings.Contains(review.Body.String(), `"canSubmit":true`) {
		t.Fatalf("offline declaration validation = %d/%s", review.Code, review.Body.String())
	}
	if catalogCalls != beforeReview {
		t.Fatal("declaration review must not query a live catalog")
	}
	if _, err := os.Stat(filepath.Join(root, ".rootlet", "instance.json")); !os.IsNotExist(err) {
		t.Fatal("validation adopted authority")
	}
	create := map[string]any{"source": "upload", "draft": draft}
	missing := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", create)
	if missing.Code == http.StatusOK {
		t.Fatal("create skipped bundled setup input verification")
	}
	if err := os.WriteFile(filepath.Join(root, "installer.jar"), []byte("verified input, not executable"), 0600); err != nil {
		t.Fatal(err)
	}
	created := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", create)
	if created.Code != http.StatusOK {
		t.Fatalf("offline imported create = %d/%s", created.Code, created.Body.String())
	}
	saved, err := manager.Configuration()
	if err != nil {
		t.Fatal(err)
	}
	if !sameImportedDefinition(t, *saved.Definition, preview.Definition) || saved.Local.Setup.Managed.Completed || saved.IdentityLocked {
		got, _ := json.Marshal(saved.Definition)
		want, _ := json.Marshal(preview.Definition)
		t.Fatalf("imported empty values or setup state changed\ngot %s\nwant %s", got, want)
	}
}

func TestRootImportReviewRejectsChangedOrRemovedSource(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(map[bool]string{false: "changed", true: "removed"}[remove], func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "instance.toml")
			original := testExternalManifest("original")
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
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
			response := performJSONRequest(t, handler, http.MethodPost, "/api/v1/onboarding/import", map[string]any{"source": "root"})
			var preview serverstate.ImportPreview
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &preview) != nil {
				t.Fatal(response.Body.String())
			}
			if remove {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte(testExternalManifest("replacement")), 0600); err != nil {
				t.Fatal(err)
			}
			created := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "root", "manifestRevision": preview.ManifestRevision, "draft": preview.Definition})
			if created.Code != http.StatusConflict {
				t.Fatalf("changed root source = %d/%s", created.Code, created.Body.String())
			}
			if _, err := os.Stat(filepath.Join(root, ".rootlet", "instance.json")); !os.IsNotExist(err) {
				t.Fatal("stale import created authority")
			}
		})
	}
}
