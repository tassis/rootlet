package settings

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStoreUsesPortableDefaultManagedDirectory(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	document, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := filepath.Join(root, ".rootlet", "java")
	if !document.Java.UsesDefault || document.Java.ManagedDirectory != "" || document.Java.EffectiveManagedDirectory != want {
		t.Fatalf("default Java settings = %+v", document.Java)
	}
	if document.ConfigurationPath != filepath.Join(root, ".rootlet", "settings.json") {
		t.Fatalf("configuration path = %q", document.ConfigurationPath)
	}
	if len(document.Revision) != 64 {
		t.Fatalf("revision length = %d, want 64", len(document.Revision))
	}
}

func TestCommittedSettingsProjectionRetainsOnlyRevisionOnFailure(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	committedRevision := strings.Repeat("a", 64)
	// Models the post-replace validation boundary after filesystem conditions
	// changed; actual Update/CAS replacement is covered by the store tests.
	document, err := store.committedDocument(storedDocument{Java: storedJavaSettings{ManagedDirectory: "../outside"}}, committedRevision)
	var invalid *ValidationError
	if !errors.As(err, &invalid) || document.Revision != committedRevision || document.Java.ManagedDirectory != "" || document.ConfigurationPath != "" {
		t.Fatalf("lost commit provenance or exposed partial settings: %+v, %v", document, err)
	}
}

func TestStorePersistsPortableCustomManagedDirectory(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	before, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	after, err := store.Update("runtime/../runtimes/java", before.Revision)
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if after.Java.UsesDefault || after.Java.ManagedDirectory != "runtimes/java" {
		t.Fatalf("custom Java settings = %+v", after.Java)
	}
	if after.Java.EffectiveManagedDirectory != filepath.Join(root, "runtimes", "java") {
		t.Fatalf("effective directory = %q", after.Java.EffectiveManagedDirectory)
	}
	settingsPath := filepath.Join(root, ".rootlet", "settings.json")
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	if !strings.Contains(string(data), `"managedDirectory": "runtimes/java"`) {
		t.Fatalf("settings.json = %s", data)
	}
	info, err := os.Stat(settingsPath)
	if err != nil {
		t.Fatalf("stat settings.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("settings.json mode = %v, want 0600", info.Mode().Perm())
	}

	reloaded, err := store.Load()
	if err != nil {
		t.Fatalf("reloaded Load() error = %v", err)
	}
	if reloaded.Java.ManagedDirectory != "runtimes/java" || reloaded.Revision != after.Revision {
		t.Fatalf("reloaded settings = %+v", reloaded)
	}
}

func TestStoreAcceptsAbsoluteManagedDirectory(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	absolute := filepath.Join(t.TempDir(), "shared-java")
	updated, err := store.Update(absolute, document.Revision)
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if updated.Java.ManagedDirectory != absolute || updated.Java.EffectiveManagedDirectory != absolute {
		t.Fatalf("absolute Java settings = %+v", updated.Java)
	}
}

func TestStoreRejectsRelativeManagedDirectoryOutsideInstance(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, err := store.Update("../shared-java", document.Revision); err == nil {
		t.Fatal("Update() accepted a relative directory outside the instance")
	} else {
		var validationErr *ValidationError
		if !errors.As(err, &validationErr) {
			t.Fatalf("Update() error = %T %v, want ValidationError", err, err)
		}
	}
}

func TestStoreUpdateRejectsExistingRelativeSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	outside := t.TempDir()
	symlinkDirectoryOrSkip(t, outside, filepath.Join(root, "shared"))

	_, err = store.Update("shared/java", document.Revision)
	var validationErr *ValidationError
	if err == nil || !errors.As(err, &validationErr) {
		t.Fatalf("Update() error = %T %v, want ValidationError", err, err)
	}
}

func TestStoreLoadRejectsRelativeSymlinkEscapeIntroducedAfterSave(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, err := store.Update("shared/java", document.Revision); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	symlinkDirectoryOrSkip(t, t.TempDir(), filepath.Join(root, "shared"))

	_, err = store.Load()
	var validationErr *ValidationError
	if err == nil || !errors.As(err, &validationErr) {
		t.Fatalf("Load() error = %T %v, want ValidationError", err, err)
	}
}

func TestStoreAllowsRelativeSymlinkThatRemainsInsideInstance(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "shared-target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatalf("create in-tree target: %v", err)
	}
	symlinkDirectoryOrSkip(t, target, filepath.Join(root, "shared"))
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	updated, err := store.Update("shared/java", document.Revision)
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if updated.Java.EffectiveManagedDirectory != filepath.Join(root, "shared", "java") {
		t.Fatalf("effective directory = %q", updated.Java.EffectiveManagedDirectory)
	}
}

func TestStoreRejectsFileAsManagedDirectory(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	file := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(file, []byte("file"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := store.Update("not-a-directory", document.Revision); err == nil {
		t.Fatal("Update() accepted a file as the managed Java directory")
	} else {
		var validationErr *ValidationError
		if !errors.As(err, &validationErr) {
			t.Fatalf("file path error = %T %v, want ValidationError", err, err)
		}
	}
}

func TestStoreRejectsStaleRevision(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, err := store.Update("first", document.Revision); err != nil {
		t.Fatalf("first Update() error = %v", err)
	}
	if _, err := store.Update("second", document.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("second Update() error = %v, want ErrConflict", err)
	}
}

func symlinkDirectoryOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" || errors.Is(err, os.ErrPermission) {
			t.Skipf("directory symlinks are unavailable: %v", err)
		}
		t.Fatalf("create directory symlink: %v", err)
	}
}
