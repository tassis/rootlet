package serverstate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdoptionRejectsSetupInputChangedBeforeCommit(t *testing.T) {
	root := t.TempDir()
	scriptPath := filepath.Join(root, "setup.sh")
	if err := os.WriteFile(scriptPath, []byte("first"), 0o700); err != nil {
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
	store := mustNewStore(t, root)
	portable := NewPortable(store)
	if err := os.WriteFile(portable.manifestPath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	portable.beforeAdoptionVerification = func() {
		if err := os.WriteFile(scriptPath, []byte("second"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := portable.Bootstrap(BootstrapRequest{Source: BootstrapSourceRoot}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Bootstrap() error = %v, want conflict", err)
	}
	if _, err := os.Stat(store.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("local configuration exists after rejected adoption: %v", err)
	}
}

func TestPortableFailuresAndPostReplaceSyncRecovery(t *testing.T) {
	for _, afterReplace := range []bool{false, true} {
		t.Run(map[bool]string{false: "before replacement", true: "after replacement"}[afterReplace], func(t *testing.T) {
			store := mustNewStore(t, t.TempDir())
			portable := NewPortable(store)
			if _, err := store.Save(validExecDocument(), State{}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(portable.manifestPath, []byte("old portable bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
			preview, err := portable.ExportPreview()
			if err != nil {
				t.Fatal(err)
			}
			failure := errors.New("injected persistence failure")
			if afterReplace {
				store.operations.syncDirectory = func(string) error { return failure }
			} else {
				store.operations.replace = func(string, string) error { return failure }
			}
			_, err = portable.OverwriteExport(ExportOverwriteRequest{ExpectedLocal: preview.LocalState, ExpectedDestination: preview.DestinationState, ConfirmOverwrite: true})
			if !errors.Is(err, failure) {
				t.Fatalf("overwrite failure = %v", err)
			}
			data, err := os.ReadFile(portable.manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			want := "old portable bytes"
			if afterReplace {
				want = preview.Content
			}
			if string(data) != want {
				t.Fatalf("visible bytes after failure = %q, want %q", data, want)
			}
			reloaded, err := portable.ExportPreview()
			if err != nil || (reloaded.DestinationState != preview.DestinationState) != afterReplace {
				t.Fatalf("reload after failed overwrite = %#v, %v", reloaded, err)
			}
		})
	}
}

func TestAdoptionRevalidatesPortableSource(t *testing.T) {
	store := mustNewStore(t, t.TempDir())
	portable := NewPortable(store)
	source := "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"server\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"
	if err := os.WriteFile(portable.manifestPath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	portable.beforeAdoptionVerification = func() {
		if err := os.WriteFile(portable.manifestPath, []byte(strings.Replace(source, "server\"", "changed\"", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := portable.Bootstrap(BootstrapRequest{Source: BootstrapSourceRoot}); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed source bootstrap = %v", err)
	}
	if _, _, err := store.Load(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("changed source created local authority: %v", err)
	}
}

func TestReviewedImportRevalidatesSourceAndSetupInputsDuringCreate(t *testing.T) {
	for _, changeSetup := range []bool{false, true} {
		t.Run(map[bool]string{false: "manifest", true: "hook input"}[changeSetup], func(t *testing.T) {
			store := mustNewStore(t, t.TempDir())
			portable := NewPortable(store)
			source := "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"hook\"\nunix=\"setup.sh\"\nargs=[]\ntimeout_seconds=60\n[process.exec]\ncommand=\"server\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"
			setup := filepath.Join(store.root, "setup.sh")
			if err := os.WriteFile(setup, []byte("first"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(portable.manifestPath, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			preview, err := portable.PreviewImport(BootstrapRequest{Source: BootstrapSourceRoot})
			if err != nil {
				t.Fatal(err)
			}
			portable.beforeAdoptionVerification = func() {
				path, content := portable.manifestPath, source+"\n# changed during adoption\n"
				if changeSetup {
					path, content = setup, "second"
				}
				if err := os.WriteFile(path, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err = portable.Bootstrap(BootstrapRequest{Source: BootstrapSourceGuided, Definition: &preview.Definition, ManifestRevision: *preview.ManifestRevision})
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("reviewed import ignored concurrent input change: %v", err)
			}
			if _, _, err := store.Load(); !errors.Is(err, ErrNotFound) {
				t.Fatalf("conflicting review created authority: %v", err)
			}
		})
	}
}
