package serverconfig

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tassis/rootlet/internal/packfile"
	rootletinstance "github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

func TestOptionalManifestRequiresExplicitBootstrapThenLocalAuthorityWins(t *testing.T) {
	root := t.TempDir()
	manifestPath := filepath.Join(root, packfile.InstanceFileName)
	if err := os.WriteFile(manifestPath, []byte(validExternalManifest("server")), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewService(mustNewStore(t, root))
	if _, err := service.EnsureAdopted(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("EnsureAdopted() before confirmation error = %v", err)
	}
	inspection, err := service.InspectManifest()
	if err != nil || !inspection.Exists || !inspection.Valid {
		t.Fatalf("InspectManifest() = %#v, %v", inspection, err)
	}
	first, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceRoot})
	if err != nil {
		t.Fatalf("EnsureAdopted() error = %v", err)
	}
	if !first.Adopted || !first.State.Exists || first.Document.FormatVersion != 2 {
		t.Fatalf("first adoption = %#v", first)
	}
	if first.Document.Local.Setup.External == nil || first.Document.Local.Setup.Mode != rootletinstance.SetupExternal {
		t.Fatalf("local setup = %#v", first.Document.Local.Setup)
	}

	if err := os.WriteFile(manifestPath, []byte("not valid TOML = ["), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := service.EnsureAdopted()
	if err != nil {
		t.Fatalf("second EnsureAdopted() error = %v", err)
	}
	if second.Adopted || second.State != first.State || second.Document.Definition.Process.Exec.Command != "server" {
		t.Fatalf("second adoption = %#v", second)
	}
}

func TestInspectAndBootstrapInvalidManifestDoNotWrite(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, packfile.InstanceFileName), []byte(`schema_version=1
kind="generic-server"
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	store := mustNewStore(t, root)
	service := NewService(store)
	inspection, inspectErr := service.InspectManifest()
	if inspectErr != nil || !inspection.Exists || inspection.Valid || len(inspection.Diagnostics) == 0 {
		t.Fatalf("InspectManifest() = %#v, %v", inspection, inspectErr)
	}
	result, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceRoot})
	if !errors.Is(err, ErrInvalidManifest) || len(result.Diagnostics) == 0 {
		t.Fatalf("EnsureAdopted() = %#v, %v", result, err)
	}
	if _, statErr := os.Stat(store.Path()); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("local configuration was written: %v", statErr)
	}
}

func TestEnsureAdoptedMalformedOrFormatOneLocalNeverFallsBack(t *testing.T) {
	for name, local := range map[string]string{
		"malformed":  `{not json`,
		"format one": `{"formatVersion":1,"definition":{},"local":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, packfile.InstanceFileName), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, DirectoryName), 0o700); err != nil {
				t.Fatal(err)
			}
			store := mustNewStore(t, root)
			if err := os.WriteFile(store.Path(), []byte(local), 0o600); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(store.Path())
			_, err := NewService(store).EnsureAdopted()
			var invalid *InvalidDocumentError
			var unsupported *UnsupportedVersionError
			if !errors.As(err, &invalid) && !errors.As(err, &unsupported) {
				t.Fatalf("EnsureAdopted() error = %v", err)
			}
			after, _ := os.ReadFile(store.Path())
			if string(after) != string(before) {
				t.Fatal("invalid local state changed")
			}
		})
	}
}

func TestBootstrapUploadOnlyWorksBeforeInitialization(t *testing.T) {
	root := t.TempDir()
	service := NewService(mustNewStore(t, root))
	result, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceUpload, Content: validExternalManifest("uploaded")})
	if err != nil || !result.Adopted {
		t.Fatalf("Bootstrap() = %#v, %v", result, err)
	}
	if _, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceUpload, Content: validExternalManifest("replacement")}); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("replacement Bootstrap() error = %v", err)
	}
}

func TestBootstrapRecordsSelectedJavaRuntimeLocally(t *testing.T) {
	root := t.TempDir()
	service := NewService(mustNewStore(t, root))
	source := `schema_version=1
kind="generic-java"
[setup]
mode="managed"
[process.java]
jvm_args=[]
args=["--foreground"]
[process.stop]
method="kill"
`
	result, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceUpload, Content: source, JavaRuntime: "system:existing-java"})
	if err != nil {
		t.Fatalf("Bootstrap() error = %v", err)
	}
	if result.Document.Local.Java == nil || result.Document.Local.Java.Runtime != "system:existing-java" {
		t.Fatalf("Bootstrap() Java runtime = %#v, want selected existing runtime", result.Document.Local.Java)
	}
}

func TestAdoptionSnapshotsHookAndBundledInstallerInputs(t *testing.T) {
	t.Run("Hook", func(t *testing.T) {
		root := t.TempDir()
		script := []byte("#!/bin/sh\nexit 0\n")
		windowsScript := []byte("@exit /b 0\r\n")
		if err := os.WriteFile(filepath.Join(root, "setup.sh"), script, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "setup.bat"), windowsScript, 0o600); err != nil {
			t.Fatal(err)
		}
		source := `schema_version=1
kind="generic-server"
[setup]
mode="hook"
unix="setup.sh"
windows="setup.bat"
args=["--server"]
timeout_seconds=60
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`
		if err := os.WriteFile(filepath.Join(root, packfile.InstanceFileName), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		result, err := NewService(mustNewStore(t, root)).Bootstrap(BootstrapRequest{Source: BootstrapSourceRoot})
		if err != nil {
			t.Fatal(err)
		}
		hook := result.Document.Local.Setup.Hook
		wantUnix := sha256.Sum256(script)
		wantWindows := sha256.Sum256(windowsScript)
		if hook == nil || hook.UnixSHA256 == nil || *hook.UnixSHA256 != formatDigest(wantUnix) || hook.WindowsSHA256 == nil || *hook.WindowsSHA256 != formatDigest(wantWindows) || len(hook.Fingerprint) != 64 {
			t.Fatalf("Hook local state = %#v", hook)
		}
	})

	t.Run("bundled installer", func(t *testing.T) {
		root := t.TempDir()
		installer := []byte("installer")
		if err := os.WriteFile(filepath.Join(root, "installer.jar"), installer, 0o600); err != nil {
			t.Fatal(err)
		}
		source := `schema_version=1
kind="generic-java"
[setup]
mode="managed"
installer="installer.jar"
[process.java]
jvm_args=[]
args=[]
[process.stop]
method="kill"
`
		if err := os.WriteFile(filepath.Join(root, packfile.InstanceFileName), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		result, err := NewService(mustNewStore(t, root)).Bootstrap(BootstrapRequest{Source: BootstrapSourceRoot})
		if err != nil {
			t.Fatal(err)
		}
		input := result.Document.Local.Setup.Managed.InstallerInput
		want := sha256.Sum256(installer)
		if input.Source != "bundled" || input.Path == nil || input.SHA256 == nil || *input.SHA256 != formatDigest(want) {
			t.Fatalf("installer input = %#v", input)
		}
	})
}

func TestAdoptionRejectsSetupInputSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	root := t.TempDir()
	external := filepath.Join(t.TempDir(), "setup.sh")
	if err := os.WriteFile(external, []byte("outside"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(root, "setup.sh")); err != nil {
		t.Fatal(err)
	}
	source := `schema_version=1
kind="generic-server"
[setup]
mode="hook"
unix="setup.sh"
args=[]
timeout_seconds=60
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`
	if err := os.WriteFile(filepath.Join(root, packfile.InstanceFileName), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	store := mustNewStore(t, root)
	if _, err := NewService(store).Bootstrap(BootstrapRequest{Source: BootstrapSourceRoot}); err == nil || !strings.Contains(err.Error(), "escapes the instance root") {
		t.Fatalf("EnsureAdopted() error = %v", err)
	}
	if _, err := os.Stat(store.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("local configuration exists after escape: %v", err)
	}
}

func TestUpdateAfterUseAllowsOperationalFieldsButRejectsIdentity(t *testing.T) {
	root := t.TempDir()
	service := NewService(mustNewStore(t, root))
	adopted, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceUpload, Content: validExternalManifest("server")})
	if err != nil {
		t.Fatal(err)
	}
	adopted.Document, adopted.State, err = service.LockIdentity(adopted.State)
	if err != nil {
		t.Fatal(err)
	}
	allowed := adopted.Document
	allowed.Definition.Name = stringPointer("Renamed")
	allowed.Definition.Process.Exec.Args = []string{"--foreground"}
	updated, state, err := service.Update(UpdateRequest{Expected: adopted.State, Definition: allowed.Definition, Local: allowed.Local})
	if err != nil || valueOfPointer(updated.Definition.Name) != "Renamed" || state == adopted.State {
		t.Fatalf("Update() = %#v, %#v, %v", updated, state, err)
	}

	forbidden := updated
	forbidden.Definition.Kind = "different-kind"
	if _, _, err := service.Update(UpdateRequest{Expected: state, Definition: forbidden.Definition, Local: forbidden.Local}); !errors.Is(err, rootletinstance.ErrIdentityImmutable) {
		t.Fatalf("identity Update() error = %v", err)
	}
}

func TestUpdateRejectsIncompleteManagedIdentityWithoutDiscardingLockedState(t *testing.T) {
	service := NewService(mustNewStore(t, t.TempDir()))
	adopted, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceUpload, Content: `schema_version=1
kind="generic-java"
[setup]
mode="managed"
[process.java]
jvm_args=[]
args=["--foreground"]
[process.stop]
method="kill"
`})
	if err != nil {
		t.Fatal(err)
	}
	artifact := rootletinstance.ProviderArtifact{ID: "test-artifact", URL: "https://provider.example/server.jar", Integrity: rootletinstance.Integrity{Algorithm: "sha1", Value: strings.Repeat("a", 40)}}
	_, lockedState, _, err := service.LockProviderArtifact(adopted.State, artifact)
	if err != nil {
		t.Fatal(err)
	}

	updated := adopted.Document
	updated.Definition.Setup = rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}}
	updated.Local.Java.Runtime = "managed:java-21"
	if _, _, err := service.Update(UpdateRequest{Expected: lockedState, Definition: updated.Definition, Local: updated.Local}); !errors.Is(err, rootletinstance.ErrIdentityImmutable) {
		t.Fatalf("incomplete managed identity update error = %v", err)
	}
	document, state, err := service.store.Load()
	if err != nil || state != lockedState {
		t.Fatalf("state after rejected identity update = %#v, %v; want %#v", state, err, lockedState)
	}
	managed := document.Local.Setup.Managed
	if document.Definition.Setup.Mode != rootletinstance.SetupManaged || managed == nil || managed.InstallerInput.ProviderArtifact == nil || *managed.InstallerInput.ProviderArtifact != artifact {
		t.Fatalf("rejected update changed locked managed state = %s / %#v", document.Definition.Config, managed)
	}
}

func TestUpdateRejectsMalformedIncompleteIdentityWithoutChangingRevision(t *testing.T) {
	for name, mutate := range map[string]func(*rootletinstance.Definition){
		"managed object missing": func(definition *rootletinstance.Definition) {
			definition.Setup.Managed = nil
		},
		"Hook object missing": func(definition *rootletinstance.Definition) {
			definition.Setup = rootletinstance.Setup{Mode: rootletinstance.SetupHook}
		},
	} {
		t.Run(name, func(t *testing.T) {
			service := NewService(mustNewStore(t, t.TempDir()))
			adopted, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceUpload, Content: `schema_version=1
kind="generic-java"
[setup]
mode="managed"
[process.java]
jvm_args=[]
args=[]
[process.stop]
method="kill"
`})
			if err != nil {
				t.Fatal(err)
			}
			definition := adopted.Document.Definition
			mutate(&definition)
			if _, _, err := service.Update(UpdateRequest{Expected: adopted.State, Definition: definition, Local: adopted.Document.Local}); err == nil {
				t.Fatal("malformed identity update succeeded")
			}
			_, state, err := service.store.Load()
			if err != nil || state != adopted.State {
				t.Fatalf("state after rejected update = %#v, %v; want %#v", state, err, adopted.State)
			}
		})
	}
}

func TestCommitHookCompletionIsRevisionGuardedAndNarrow(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "setup.sh"), []byte("setup"), 0o700); err != nil {
		t.Fatal(err)
	}
	source := `schema_version=1
kind="generic-server"
[setup]
mode="hook"
unix="setup.sh"
args=[]
timeout_seconds=60
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`
	service := NewService(mustNewStore(t, root))
	adopted, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceUpload, Content: source})
	if err != nil {
		t.Fatal(err)
	}
	adopted.Document, adopted.State, err = service.LockIdentity(adopted.State)
	if err != nil {
		t.Fatal(err)
	}
	changedIdentity := adopted.Document.Definition
	changedIdentity.Kind = "different-kind"
	if _, _, err := service.Update(UpdateRequest{Expected: adopted.State, Definition: changedIdentity, Local: adopted.Document.Local}); !errors.Is(err, rootletinstance.ErrIdentityImmutable) {
		t.Fatalf("incomplete Hook identity update error = %v", err)
	}
	if _, _, err := service.CommitHookCompletion(State{Exists: true, Revision: strings.Repeat("0", 64)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale completion error = %v", err)
	}
	document, state, err := service.CommitHookCompletion(adopted.State)
	if err != nil {
		t.Fatal(err)
	}
	if document.Local.Setup.Hook.CompletedFingerprint == nil || *document.Local.Setup.Hook.CompletedFingerprint != document.Local.Setup.Hook.Fingerprint || state == adopted.State {
		t.Fatalf("completion = %#v, state = %#v", document.Local.Setup.Hook, state)
	}
}

func TestProviderArtifactLockIsRevisionGuardedImmutableAndIdempotent(t *testing.T) {
	root := t.TempDir()
	source := `schema_version=1
kind="generic-java"
[setup]
mode="managed"
[process.java]
jvm_args=[]
args=[]
[process.stop]
method="kill"
`
	service := NewService(mustNewStore(t, root))
	adopted, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceUpload, Content: source})
	if err != nil {
		t.Fatal(err)
	}
	adopted.Document, adopted.State, err = service.LockIdentity(adopted.State)
	if err != nil {
		t.Fatal(err)
	}
	incompleteChangedIdentity := adopted.Document.Definition
	incompleteChangedIdentity.Setup = rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}}
	if _, _, err := service.Update(UpdateRequest{Expected: adopted.State, Definition: incompleteChangedIdentity, Local: adopted.Document.Local}); !errors.Is(err, rootletinstance.ErrIdentityImmutable) {
		t.Fatalf("incomplete managed identity update error = %v", err)
	}
	artifact := rootletinstance.ProviderArtifact{ID: "test-artifact", URL: "https://provider.example/server.jar", Integrity: rootletinstance.Integrity{Algorithm: "sha1", Value: strings.Repeat("a", 40)}}
	locked, state, reused, err := service.LockProviderArtifact(adopted.State, artifact)
	if err != nil || reused || locked != artifact || state == adopted.State {
		t.Fatalf("LockProviderArtifact() = %#v, %#v, %t, %v", locked, state, reused, err)
	}
	locked, unchanged, reused, err := service.LockProviderArtifact(state, artifact)
	if err != nil || !reused || locked != artifact || unchanged != state {
		t.Fatalf("idempotent lock = %#v, %#v, %t, %v", locked, unchanged, reused, err)
	}
	changed := artifact
	changed.Integrity.Value = strings.Repeat("b", 40)
	if _, _, _, err := service.LockProviderArtifact(state, changed); !errors.Is(err, ErrProviderArtifactConflict) {
		t.Fatalf("changed lock error = %v", err)
	}
	if _, _, _, err := service.LockProviderArtifact(adopted.State, artifact); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale lock error = %v", err)
	}
	launch := rootletinstance.GeneratedLaunch{Mode: "jar", Jar: stringPointer(".rootlet/cache/setup/sha1-" + artifact.Integrity.Value)}
	if _, _, err := service.CommitManagedCompletion(adopted.State, launch); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale managed completion error = %v", err)
	}
	completed, completedState, err := service.CommitManagedCompletion(state, launch)
	if err != nil || !completed.Local.Setup.Managed.Completed || completedState == state {
		t.Fatalf("CommitManagedCompletion() = %#v, %#v, %v", completed.Local.Setup.Managed, completedState, err)
	}
	if _, unchanged, err := service.CommitManagedCompletion(completedState, launch); err != nil || unchanged != completedState {
		t.Fatalf("idempotent completion state = %#v, error = %v", unchanged, err)
	}
	editedDefinition := completed.Definition
	editedDefinition.Name = stringPointer("Renamed after preparation")
	publicLocal := completed.Local
	publicLocal.Setup = rootletinstance.LocalSetup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedLocalState{}}
	edited, editedState, err := service.Update(UpdateRequest{Expected: completedState, Definition: editedDefinition, Local: publicLocal})
	if err != nil || edited.Local.Setup.Managed == nil || !edited.Local.Setup.Managed.Completed || edited.Local.Setup.Managed.GeneratedLaunch == nil {
		t.Fatalf("public marker update did not preserve completed setup = %#v, %#v, %v", edited.Local.Setup, editedState, err)
	}
	completed = edited
	completedState = editedState
	changedIdentity := completed.Definition
	changedIdentity.Setup = rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}}
	if _, _, err := service.Update(UpdateRequest{Expected: completedState, Definition: changedIdentity, Local: completed.Local}); !errors.Is(err, rootletinstance.ErrIdentityImmutable) {
		t.Fatalf("completed managed identity update error = %v", err)
	}
	changedLaunch := launch
	changedLaunch.Jar = stringPointer("different.jar")
	if _, _, err := service.CommitManagedCompletion(completedState, changedLaunch); !errors.Is(err, ErrManagedCompletionConflict) {
		t.Fatalf("changed completion error = %v", err)
	}
}

func TestExportUsesLocalDefinitionAndExcludesLocalState(t *testing.T) {
	root := t.TempDir()
	manifestPath := filepath.Join(root, packfile.InstanceFileName)
	if err := os.WriteFile(manifestPath, []byte(validExternalManifest("pack-server")), 0o640); err != nil {
		t.Fatal(err)
	}
	service := NewService(mustNewStore(t, root))
	adopted, err := service.Bootstrap(BootstrapRequest{Source: BootstrapSourceRoot})
	if err != nil {
		t.Fatal(err)
	}
	document := adopted.Document
	document.Definition.Process.Exec.Command = "operator-server"
	_, localState, err := service.Update(UpdateRequest{Expected: adopted.State, Definition: document.Definition, Local: document.Local})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := service.ExportPreview()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview.Content, `command = "operator-server"`) || strings.Contains(preview.Content, "formatVersion") || strings.Contains(preview.Content, "local") {
		t.Fatalf("export content = %s", preview.Content)
	}
	if _, err := service.OverwriteExport(ExportOverwriteRequest{ExpectedLocal: localState, ExpectedDestination: preview.DestinationState}); !errors.Is(err, ErrExportConfirmation) {
		t.Fatalf("unconfirmed overwrite error = %v", err)
	}
	if _, err := service.OverwriteExport(ExportOverwriteRequest{ExpectedLocal: localState, ExpectedDestination: preview.DestinationState, ConfirmOverwrite: true}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(manifestPath)
	if string(data) != preview.Content {
		t.Fatalf("written export differs:\n%s\nwant:\n%s", data, preview.Content)
	}
}

func validExternalManifest(command string) string {
	return `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="` + command + `"
args=[]
[process.stop]
method="kill"
`
}

func formatDigest(value [32]byte) string {
	const hex = "0123456789abcdef"
	buffer := make([]byte, len(value)*2)
	for index, current := range value {
		buffer[index*2] = hex[current>>4]
		buffer[index*2+1] = hex[current&0x0f]
	}
	return string(buffer)
}

func valueOfPointer[T any](value *T) T {
	if value == nil {
		var zero T
		return zero
	}
	return *value
}

// Test vocabulary aliases keep the original contract cases readable while the
// production service explicitly uses the owning packages.
type State = serverstate.State
type BootstrapRequest = serverstate.BootstrapRequest
type ExportOverwriteRequest = serverstate.ExportOverwriteRequest
type InvalidDocumentError = serverstate.InvalidDocumentError
type UnsupportedVersionError = serverstate.UnsupportedVersionError

const (
	DirectoryName         = serverstate.DirectoryName
	BootstrapSourceRoot   = serverstate.BootstrapSourceRoot
	BootstrapSourceUpload = serverstate.BootstrapSourceUpload
)

var (
	ErrNotFound           = serverstate.ErrNotFound
	ErrConflict           = serverstate.ErrConflict
	ErrInvalidManifest    = serverstate.ErrInvalidManifest
	ErrAlreadyInitialized = serverstate.ErrAlreadyInitialized
	ErrExportConfirmation = serverstate.ErrExportConfirmation
)

func mustNewStore(t *testing.T, root string) *serverstate.Store {
	t.Helper()
	store, err := serverstate.New(root, func(kind string) (rootletinstance.KindCodec, bool) {
		// The service tests exercise generic transaction/acquisition authority.
		// A test acquisition capability enables managed mode without game rules.
		return &rootletinstance.GenericCodec{AllowManaged: true}, kind == "generic-server" || kind == "generic-java"
	})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func stringPointer(value string) *string { return &value }

func TestConcurrentServiceUpdatesOnlyOneRevisionWins(t *testing.T) {
	root := t.TempDir()
	first := NewService(mustNewStore(t, root))
	second := NewService(mustNewStore(t, root))
	initial, err := first.Bootstrap(BootstrapRequest{Source: BootstrapSourceUpload, Content: validExternalManifest("server")})
	if err != nil {
		t.Fatal(err)
	}
	start, results := make(chan struct{}), make(chan error, 2)
	for index, service := range []*Service{first, second} {
		go func(index int, service *Service) {
			<-start
			definition := initial.Document.Definition
			definition.Name = stringPointer([]string{"first", "second"}[index])
			_, _, err := service.Update(UpdateRequest{Expected: initial.State, Definition: definition, Local: initial.Document.Local})
			results <- err
		}(index, service)
	}
	close(start)
	successes, conflicts := 0, 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			successes++
		case errors.Is(err, serverstate.ErrConflict):
			conflicts++
		default:
			t.Fatalf("concurrent update: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent update outcomes = %d success / %d conflict", successes, conflicts)
	}
}
