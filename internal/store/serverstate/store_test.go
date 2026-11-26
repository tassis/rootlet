package serverstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	rootletinstance "github.com/tassis/rootlet/internal/server"
)

func TestStoreLoadReportsMissingStateAndPath(t *testing.T) {
	root := t.TempDir()
	store := mustNewStore(t, root)
	_, state, err := store.Load()
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() error = %v, want ErrNotFound", err)
	}
	if state != (State{}) {
		t.Fatalf("state = %+v, want missing", state)
	}
	if !strings.Contains(err.Error(), filepath.Join(root, DirectoryName, FileName)) {
		t.Fatalf("error does not contain configuration path: %v", err)
	}
}

func TestStoreAtomicCreateRoundTripAndPermissions(t *testing.T) {
	root := t.TempDir()
	store := mustNewStore(t, root)
	document := validJavaDocument()
	state, err := store.Save(document, State{})
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if !state.Exists || len(state.Revision) != 64 {
		t.Fatalf("state = %+v", state)
	}
	directoryInfo, err := os.Stat(filepath.Join(root, DirectoryName))
	if err != nil {
		t.Fatalf("stat directory: %v", err)
	}
	if runtime.GOOS != "windows" && directoryInfo.Mode().Perm() != 0o700 {
		t.Fatalf("directory permissions = %o, want 700", directoryInfo.Mode().Perm())
	}
	fileInfo, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}
	if runtime.GOOS != "windows" && fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("file permissions = %o, want 600", fileInfo.Mode().Perm())
	}
	data, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	for _, expected := range []string{`"formatVersion": 2`, `"name": null`, `"initialHeap": null`, `"unixArgsFile": null`, `"external": {}`} {
		if !strings.Contains(string(data), expected) {
			t.Fatalf("stored JSON does not contain %s:\n%s", expected, data)
		}
	}
	loaded, loadedState, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, document) || loadedState != state {
		t.Fatalf("Load() = %+v, %+v; want %+v, %+v", loaded, loadedState, document, state)
	}
}

func TestStoreRoundTripsEverySetupUnion(t *testing.T) {
	for name, document := range map[string]Document{
		"managed":  validManagedDocument(),
		"hook":     validHookDocument(),
		"external": validExecDocument(),
	} {
		t.Run(name, func(t *testing.T) {
			store := mustNewStore(t, t.TempDir())
			state, err := store.Save(document, State{})
			if err != nil {
				t.Fatalf("Save() error = %v", err)
			}
			loaded, loadedState, err := store.Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !reflect.DeepEqual(loaded, document) || loadedState != state {
				t.Fatalf("Load() = %#v, %#v; want %#v, %#v", loaded, loadedState, document, state)
			}
		})
	}
}

func TestStoreRoundTripsRuntimeVersionWithoutGameMetadata(t *testing.T) {
	document := validJavaDocument()
	document.Definition.Process.Java.MinimumVersion = intPointer(21)
	store := mustNewStore(t, t.TempDir())

	state, err := store.Save(document, State{})
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, loadedState, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, document) || loadedState != state {
		t.Fatalf("Load() = %#v, %#v; want %#v, %#v", loaded, loadedState, document, state)
	}
}

func TestStoreAtomicUpdatePreservesExistingPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission preservation is not observable on Windows")
	}
	store := mustNewStore(t, t.TempDir())
	state, err := store.Save(validJavaDocument(), State{})
	if err != nil {
		t.Fatalf("initial Save() error = %v", err)
	}
	if err := os.Chmod(store.Path(), 0o640); err != nil {
		t.Fatalf("Chmod() error = %v", err)
	}
	document := validJavaDocument()
	document.Definition.Name = stringPointer("Updated")
	next, err := store.Save(document, state)
	if err != nil {
		t.Fatalf("update Save() error = %v", err)
	}
	if next == state {
		t.Fatal("revision did not change")
	}
	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("permissions = %o, want 640", info.Mode().Perm())
	}
}

func TestStoreAtomicCreateAndUpdateAcrossStoreInstances(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		root := t.TempDir()
		stores := []*Store{mustNewStore(t, root), mustNewStore(t, root)}
		documents := []Document{validJavaDocument(), validJavaDocument()}
		documents[1].Definition.Name = stringPointer("Second")
		results := concurrentSaves(stores, documents, State{})
		assertOneSuccessOneConflict(t, results)
	})

	t.Run("update", func(t *testing.T) {
		root := t.TempDir()
		first := mustNewStore(t, root)
		state, err := first.Save(validJavaDocument(), State{})
		if err != nil {
			t.Fatalf("initial Save() error = %v", err)
		}
		stores := []*Store{first, mustNewStore(t, root)}
		documents := []Document{validJavaDocument(), validJavaDocument()}
		documents[0].Definition.Name = stringPointer("First")
		documents[1].Definition.Name = stringPointer("Second")
		results := concurrentSaves(stores, documents, state)
		assertOneSuccessOneConflict(t, results)
	})
}

func TestStoreConflictDetectsExistenceAndRevisionRaces(t *testing.T) {
	t.Run("missing becomes empty", func(t *testing.T) {
		root := t.TempDir()
		store := mustNewStore(t, root)
		if err := os.Mkdir(filepath.Join(root, DirectoryName), 0o700); err != nil {
			t.Fatalf("Mkdir() error = %v", err)
		}
		if err := os.WriteFile(store.Path(), nil, 0o600); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		_, err := store.Save(validJavaDocument(), State{})
		assertConflict(t, err)
	})

	t.Run("existing deleted", func(t *testing.T) {
		store := mustNewStore(t, t.TempDir())
		state, err := store.Save(validJavaDocument(), State{})
		if err != nil {
			t.Fatalf("Save() error = %v", err)
		}
		if err := os.Remove(store.Path()); err != nil {
			t.Fatalf("Remove() error = %v", err)
		}
		_, err = store.Save(validJavaDocument(), state)
		assertConflict(t, err)
	})

	t.Run("existing recreated with different content", func(t *testing.T) {
		store := mustNewStore(t, t.TempDir())
		state, err := store.Save(validJavaDocument(), State{})
		if err != nil {
			t.Fatalf("Save() error = %v", err)
		}
		if err := os.Remove(store.Path()); err != nil {
			t.Fatalf("Remove() error = %v", err)
		}
		replacement := validJavaDocument()
		replacement.Definition.Name = stringPointer("External")
		if err := os.WriteFile(store.Path(), marshalDocument(t, replacement), 0o600); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		_, err = store.Save(validJavaDocument(), state)
		assertConflict(t, err)
	})

	t.Run("stale revision", func(t *testing.T) {
		store := mustNewStore(t, t.TempDir())
		state, err := store.Save(validJavaDocument(), State{})
		if err != nil {
			t.Fatalf("Save() error = %v", err)
		}
		stale := state
		stale.Revision = strings.Repeat("0", 64)
		_, err = store.Save(validJavaDocument(), stale)
		assertConflict(t, err)
	})
}

func TestStoreMalformedDocumentIsPreserved(t *testing.T) {
	root := t.TempDir()
	store := mustNewStore(t, root)
	if err := os.Mkdir(filepath.Join(root, DirectoryName), 0o700); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}
	original := []byte("{not JSON\n")
	if err := os.WriteFile(store.Path(), original, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	_, state, err := store.Load()
	var invalid *InvalidDocumentError
	if !errors.As(err, &invalid) {
		t.Fatalf("Load() error = %v, want InvalidDocumentError", err)
	}
	if invalid.Path != store.Path() || invalid.Revision != state.Revision || !state.Exists {
		t.Fatalf("invalid error/state = %+v, %+v", invalid, state)
	}
	if _, err := store.Save(validJavaDocument(), state); !errors.As(err, &invalid) {
		t.Fatalf("Save() error = %v, want InvalidDocumentError", err)
	}
	assertFileBytes(t, store.Path(), original)
}

func TestStoreRejectsUnsupportedVersionWithoutChangingFile(t *testing.T) {
	root := t.TempDir()
	store := mustNewStore(t, root)
	if err := os.Mkdir(filepath.Join(root, DirectoryName), 0o700); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}
	original := []byte(`{"formatVersion":1,"definition":{},"local":{}}`)
	if err := os.WriteFile(store.Path(), original, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	_, state, err := store.Load()
	var unsupported *UnsupportedVersionError
	if !errors.As(err, &unsupported) || unsupported.Version != 1 || unsupported.Path != store.Path() || unsupported.Revision != state.Revision {
		t.Fatalf("Load() error/state = %v, %+v", err, state)
	}
	if _, err := store.Save(validJavaDocument(), state); !errors.As(err, &unsupported) {
		t.Fatalf("Save() error = %v, want UnsupportedVersionError", err)
	}
	assertFileBytes(t, store.Path(), original)
}

func TestStoreRejectsInvalidFormatVersionTypes(t *testing.T) {
	for _, value := range []string{"null", `"1"`, "1.5", "true"} {
		t.Run(value, func(t *testing.T) {
			root := t.TempDir()
			store := mustNewStore(t, root)
			if err := os.Mkdir(filepath.Join(root, DirectoryName), 0o700); err != nil {
				t.Fatalf("Mkdir() error = %v", err)
			}
			data := []byte(fmt.Sprintf(`{"formatVersion":%s,"definition":{},"local":{}}`, value))
			if err := os.WriteFile(store.Path(), data, 0o600); err != nil {
				t.Fatalf("WriteFile() error = %v", err)
			}
			_, _, err := store.Load()
			var invalid *InvalidDocumentError
			var unsupported *UnsupportedVersionError
			if !errors.As(err, &invalid) || errors.As(err, &unsupported) {
				t.Fatalf("Load() error = %v, want InvalidDocumentError", err)
			}
			assertFileBytes(t, store.Path(), data)
		})
	}
}

func TestStoreRejectsIncompleteUnknownAndInapplicableLocalFields(t *testing.T) {
	tests := []struct {
		name string
		data func(t *testing.T) []byte
	}{
		{
			name: "unknown execution history cannot default to editable",
			data: func(t *testing.T) []byte {
				data := marshalDocument(t, validExecDocument())
				return []byte(strings.Replace(string(data), `"identityLocked": false,`, "", 1))
			},
		},
		{
			name: "missing nullable field",
			data: func(t *testing.T) []byte {
				data := marshalDocument(t, validJavaDocument())
				return []byte(strings.Replace(string(data), `"name": null,`, "", 1))
			},
		},
		{
			name: "unknown field",
			data: func(t *testing.T) []byte {
				data := marshalDocument(t, validJavaDocument())
				return []byte(strings.Replace(string(data), `"formatVersion": 2,`, `"formatVersion": 2, "future": true,`, 1))
			},
		},
		{
			name: "Java local missing",
			data: func(t *testing.T) []byte {
				document := validJavaDocument()
				document.Local.Java = nil
				return marshalDocument(t, document)
			},
		},
		{
			name: "Java local on exec",
			data: func(t *testing.T) []byte {
				document := validExecDocument()
				document.Local.Java = &rootletinstance.JavaLocalState{Runtime: "auto"}
				return marshalDocument(t, document)
			},
		},
		{
			name: "generated launch missing nullable field",
			data: func(t *testing.T) []byte {
				document := validManagedDocument()
				jar := "server.jar"
				document.Local.Setup.Managed.Completed = true
				document.Local.Setup.Managed.GeneratedLaunch = &rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeJar, Jar: &jar}
				data := marshalDocument(t, document)
				return []byte(strings.Replace(string(data), `"unixArgsFile": null,`, "", 1))
			},
		},
		{
			name: "provider artifact missing integrity field",
			data: func(t *testing.T) []byte {
				document := validManagedDocument()
				document.Local.Setup.Managed.InstallerInput.ProviderArtifact = &rootletinstance.ProviderArtifact{
					ID: "vanilla:1.21.1", URL: "https://piston-data.mojang.com/server.jar", Integrity: rootletinstance.Integrity{Algorithm: "sha256", Value: strings.Repeat("a", 64)},
				}
				data := marshalDocument(t, document)
				return []byte(strings.Replace(string(data), `"algorithm": "sha256",`, "", 1))
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			store := mustNewStore(t, root)
			if err := os.Mkdir(filepath.Join(root, DirectoryName), 0o700); err != nil {
				t.Fatalf("Mkdir() error = %v", err)
			}
			data := test.data(t)
			if err := os.WriteFile(store.Path(), data, 0o600); err != nil {
				t.Fatalf("WriteFile() error = %v", err)
			}
			if _, _, err := store.Load(); err == nil {
				t.Fatal("Load() accepted invalid document")
			} else {
				var invalid *InvalidDocumentError
				if !errors.As(err, &invalid) {
					t.Fatalf("Load() error = %v, want InvalidDocumentError", err)
				}
			}
			assertFileBytes(t, store.Path(), data)
		})
	}
}

func TestStoreRejectsNonCanonicalGeneratedLaunchPaths(t *testing.T) {
	for _, path := range []string{"../server.jar", "/server.jar", `C:\server.jar`, "dir//server.jar", "./server.jar", `dir\server.jar`} {
		t.Run(path, func(t *testing.T) {
			document := validManagedDocument()
			document.Local.Setup.Managed.Completed = true
			document.Local.Setup.Managed.GeneratedLaunch = &rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeJar, Jar: &path}
			if _, err := mustNewStore(t, t.TempDir()).Save(document, State{}); err == nil {
				t.Fatalf("Save() accepted generated launch path %q", path)
			}
		})
	}
}

func TestStoreRejectsInvalidHookFingerprintNullArgsAndRuntimePaths(t *testing.T) {
	t.Run("Hook fingerprint mismatch", func(t *testing.T) {
		document := validHookDocument()
		document.Local.Setup.Hook.Fingerprint = strings.Repeat("b", 64)
		if _, err := mustNewStore(t, t.TempDir()).Save(document, State{}); err == nil {
			t.Fatal("Save() accepted mismatched Hook fingerprint")
		}
		root := t.TempDir()
		store := mustNewStore(t, root)
		if err := os.Mkdir(filepath.Join(root, DirectoryName), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(store.Path(), marshalDocument(t, document), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.Load(); err == nil {
			t.Fatal("Load() accepted mismatched Hook fingerprint")
		}
	})
	t.Run("Hook args null", func(t *testing.T) {
		document := validHookDocument()
		document.Definition.Setup.Hook.Args = nil
		if _, err := mustNewStore(t, t.TempDir()).Save(document, State{}); err == nil {
			t.Fatal("Save() accepted null Hook args")
		}
	})
	for _, runtimeID := range []string{"/usr/bin/java", `C:\java.exe`, "managed:temurin/21", "system:two words", "unknown"} {
		t.Run("runtime "+runtimeID, func(t *testing.T) {
			document := validManagedDocument()
			document.Local.Java.Runtime = runtimeID
			if _, err := mustNewStore(t, t.TempDir()).Save(document, State{}); err == nil {
				t.Fatalf("Save() accepted runtime ID %q", runtimeID)
			}
		})
	}
}

func TestStoreSymlinkSafety(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	t.Run("Rootlet directory", func(t *testing.T) {
		root := t.TempDir()
		external := t.TempDir()
		if err := os.Symlink(external, filepath.Join(root, DirectoryName)); err != nil {
			t.Fatalf("Symlink() error = %v", err)
		}
		store := mustNewStore(t, root)
		if _, _, err := store.Load(); err == nil || !strings.Contains(err.Error(), filepath.Join(root, DirectoryName)) {
			t.Fatalf("Load() error = %v", err)
		}
		if _, err := store.Save(validJavaDocument(), State{}); err == nil {
			t.Fatal("Save() accepted symlinked .rootlet directory")
		}
	})

	t.Run("instance file", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, DirectoryName), 0o700); err != nil {
			t.Fatalf("Mkdir() error = %v", err)
		}
		target := filepath.Join(root, "target.json")
		if err := os.WriteFile(target, marshalDocument(t, validJavaDocument()), 0o600); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		store := mustNewStore(t, root)
		if err := os.Symlink(target, store.Path()); err != nil {
			t.Fatalf("Symlink() error = %v", err)
		}
		if _, _, err := store.Load(); err == nil || !strings.Contains(err.Error(), store.Path()) {
			t.Fatalf("Load() error = %v", err)
		}
		if _, err := store.Save(validJavaDocument(), State{}); err == nil {
			t.Fatal("Save() accepted symlinked instance.json")
		}
	})
}

func TestStoreRejectsInvalidExpectedState(t *testing.T) {
	store := mustNewStore(t, t.TempDir())
	for _, state := range []State{{Exists: true}, {Exists: false, Revision: "revision"}} {
		if _, err := store.Save(validJavaDocument(), state); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), store.Path()) {
			t.Fatalf("Save(%+v) error = %v", state, err)
		}
	}
}

func TestStoreAtomicFailuresPreservePreviousBytes(t *testing.T) {
	stages := []string{"create", "chmod", "write", "sync", "close", "replace"}
	for _, stage := range stages {
		t.Run(stage, func(t *testing.T) {
			store := mustNewStore(t, t.TempDir())
			state, err := store.Save(validJavaDocument(), State{})
			if err != nil {
				t.Fatalf("initial Save() error = %v", err)
			}
			before, err := os.ReadFile(store.Path())
			if err != nil {
				t.Fatalf("ReadFile() error = %v", err)
			}
			failure := errors.New("injected " + stage + " failure")
			operations := store.operations
			switch stage {
			case "create":
				operations.createTemp = func(string, string) (temporaryFile, error) { return nil, failure }
			case "replace":
				operations.replace = func(string, string) error { return failure }
			default:
				createTemp := operations.createTemp
				operations.createTemp = func(directory, pattern string) (temporaryFile, error) {
					file, err := createTemp(directory, pattern)
					if err != nil {
						return nil, err
					}
					return &failingTemporaryFile{temporaryFile: file, stage: stage, failure: failure}, nil
				}
			}
			store.operations = operations
			updated := validJavaDocument()
			updated.Definition.Name = stringPointer("Updated")
			if _, err := store.Save(updated, state); !errors.Is(err, failure) {
				t.Fatalf("Save() error = %v, want injected failure", err)
			}
			assertFileBytes(t, store.Path(), before)
		})
	}
}

func TestStoreSyncFailureAfterReplaceRequiresReload(t *testing.T) {
	store := mustNewStore(t, t.TempDir())
	document := validExecDocument()
	previous, err := store.Save(document, State{})
	if err != nil {
		t.Fatal(err)
	}
	document.Definition.Name = stringPointer("saved despite sync failure")
	failure := errors.New("injected directory sync failure")
	store.operations.syncDirectory = func(string) error { return failure }
	if _, err := store.Save(document, previous); !errors.Is(err, failure) {
		t.Fatalf("Save() = %v", err)
	}
	visible, current, err := store.Load()
	if err != nil || current == previous || visible.Definition.Name == nil || *visible.Definition.Name != "saved despite sync failure" {
		t.Fatalf("reload after sync failure = %#v, %#v, %v", visible, current, err)
	}
	if _, err := store.Save(document, previous); !errors.Is(err, ErrConflict) {
		t.Fatalf("blind retry with stale revision = %v", err)
	}
}

func TestStoreNewErrorsReferenceConfigurationPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing")
	_, err := New(root)
	if err == nil {
		t.Fatal("New() accepted missing root")
	}
	var pathError *PathError
	if !errors.As(err, &pathError) || pathError.Path != filepath.Join(root, DirectoryName, FileName) {
		t.Fatalf("New() error = %v, path = %q", err, pathError.Path)
	}
}

func TestNormalizedLockKeyFoldsCaseWhenRequired(t *testing.T) {
	first := normalizedLockKey(filepath.Join("Root", ".rootlet", "instance.json"), true)
	second := normalizedLockKey(filepath.Join("root", ".ROOTLET", "INSTANCE.JSON"), true)
	if first != second {
		t.Fatalf("case-insensitive keys differ: %q != %q", first, second)
	}
	if normalizedLockKey("Root", false) == normalizedLockKey("root", false) {
		t.Fatal("case-sensitive keys were folded")
	}
}

func validJavaDocument() Document {
	return Document{
		FormatVersion: FormatVersion,
		Definition: rootletinstance.Definition{
			Kind:   "generic-java",
			Config: json.RawMessage(`{}`),
			Setup:  rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}},
			Process: rootletinstance.Process{
				Family: rootletinstance.FamilyJava,
				Java: &rootletinstance.JavaProcess{
					Mode:        "jar",
					JVMArgs:     []string{},
					Jar:         stringPointer("server.jar"),
					MaximumHeap: stringPointer("2G"),
					Args:        []string{"nogui"},
				},
				Stop: rootletinstance.StopPolicy{
					Method:         "stdin",
					Command:        stringPointer("stop"),
					TimeoutSeconds: intPointer(30),
				},
			},
		},
		Local: rootletinstance.LocalState{
			ProviderState: json.RawMessage(`null`),
			Java:          &rootletinstance.JavaLocalState{Runtime: "auto"},
			Setup:         rootletinstance.LocalSetup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalLocalState{}},
		},
	}
}

func validExecDocument() Document {
	return Document{
		FormatVersion: FormatVersion,
		Definition: rootletinstance.Definition{
			Kind:   "generic-server",
			Config: json.RawMessage(`{}`),
			Setup:  rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}},
			Process: rootletinstance.Process{
				Family: rootletinstance.FamilyExec,
				Exec:   &rootletinstance.ExecProcess{Command: "server", Args: []string{}},
				Stop:   rootletinstance.StopPolicy{Method: "kill"},
			},
		},
		Local: rootletinstance.LocalState{
			ProviderState: json.RawMessage(`null`),
			Setup:         rootletinstance.LocalSetup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalLocalState{}},
		},
	}
}

func validManagedDocument() Document {
	command, timeout := "stop", 30
	return Document{
		FormatVersion: FormatVersion,
		Definition: rootletinstance.Definition{
			Kind:   "test-managed",
			Config: json.RawMessage(`{}`),
			Setup:  rootletinstance.Setup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedSetup{}},
			Process: rootletinstance.Process{
				Family: rootletinstance.FamilyJava,
				Java:   &rootletinstance.JavaProcess{JVMArgs: []string{}, Args: []string{"--nogui"}},
				Stop:   rootletinstance.StopPolicy{Method: "stdin", Command: &command, TimeoutSeconds: &timeout},
			},
		},
		Local: rootletinstance.LocalState{
			ProviderState: json.RawMessage(`null`),
			Java:          &rootletinstance.JavaLocalState{Runtime: "auto"},
			Setup: rootletinstance.LocalSetup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedLocalState{
				InstallerInput: rootletinstance.InstallerInput{Source: "provider"},
			}},
		},
	}
}

func validHookDocument() Document {
	unix, jar := "setup.sh", "server.jar"
	digest := strings.Repeat("a", 64)
	hookSetup := rootletinstance.HookSetup{Unix: &unix, Args: []string{}, TimeoutSeconds: 60}
	fingerprint := hookFingerprint(hookSetup, &digest, nil)
	return Document{
		FormatVersion: FormatVersion,
		Definition: rootletinstance.Definition{
			Kind:   "generic-java",
			Config: json.RawMessage(`{}`),
			Setup:  rootletinstance.Setup{Mode: rootletinstance.SetupHook, Hook: &hookSetup},
			Process: rootletinstance.Process{
				Family: rootletinstance.FamilyJava,
				Java:   &rootletinstance.JavaProcess{Mode: "jar", JVMArgs: []string{}, Jar: &jar, Args: []string{}},
				Stop:   rootletinstance.StopPolicy{Method: "kill"},
			},
		},
		Local: rootletinstance.LocalState{
			ProviderState: json.RawMessage(`null`),
			Java:          &rootletinstance.JavaLocalState{Runtime: "auto"},
			Setup: rootletinstance.LocalSetup{Mode: rootletinstance.SetupHook, Hook: &rootletinstance.HookLocalState{
				Fingerprint: fingerprint, UnixSHA256: &digest,
			}},
		},
	}
}

func mustNewStore(t *testing.T, root string) *Store {
	t.Helper()
	store, err := New(root, func(kind string) (rootletinstance.KindCodec, bool) {
		if kind == "test-managed" {
			return &rootletinstance.GenericCodec{AllowManaged: true}, true
		}
		return rootletinstance.GenericCodecs(kind)
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return store
}

func marshalDocument(t *testing.T, document Document) []byte {
	t.Helper()
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent() error = %v", err)
	}
	return append(data, '\n')
}

func assertConflict(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("error = %v, want ErrConflict", err)
	}
}

func assertFileBytes(t *testing.T, path string, expected []byte) {
	t.Helper()
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(actual) != string(expected) {
		t.Fatalf("file changed\nactual: %q\nexpected: %q", actual, expected)
	}
}

func concurrentSaves(stores []*Store, documents []Document, expected State) []error {
	start := make(chan struct{})
	results := make([]error, len(stores))
	var wait sync.WaitGroup
	for index := range stores {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			<-start
			_, results[index] = stores[index].Save(documents[index], expected)
		}(index)
	}
	close(start)
	wait.Wait()
	return results
}

func assertOneSuccessOneConflict(t *testing.T, results []error) {
	t.Helper()
	successes := 0
	conflicts := 0
	for _, err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected Save() error = %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("results = %v, want one success and one conflict", results)
	}
}

type failingTemporaryFile struct {
	temporaryFile
	stage   string
	failure error
}

func (f *failingTemporaryFile) Chmod(mode os.FileMode) error {
	if f.stage == "chmod" {
		return f.failure
	}
	return f.temporaryFile.Chmod(mode)
}

func (f *failingTemporaryFile) Write(data []byte) (int, error) {
	if f.stage == "write" {
		return 0, f.failure
	}
	return f.temporaryFile.Write(data)
}

func (f *failingTemporaryFile) Sync() error {
	if f.stage == "sync" {
		return f.failure
	}
	return f.temporaryFile.Sync()
}

func (f *failingTemporaryFile) Close() error {
	err := f.temporaryFile.Close()
	if f.stage == "close" {
		return f.failure
	}
	return err
}

func stringPointer(value string) *string { return &value }
func intPointer(value int) *int          { return &value }
