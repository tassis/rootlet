package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testLaunch struct {
	Type string `toml:"type"`
	Jar  string `toml:"jar"`
}

func TestLoadDecodesVersionedManifestAndLaunch(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, `
schema_version = 1

[service]
name = "Traveler's Echoes"
version = "1.0.0"
type = "minecraft-java"

[launch]
type = "jar"
jar = "server.jar"
`)

	document, err := Load(root)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	var launch testLaunch
	if err := document.DecodeLaunch(&launch); err != nil {
		t.Fatalf("DecodeLaunch() error = %v", err)
	}
	if document.Service.Name != "Traveler's Echoes" || document.Service.Type != "minecraft-java" {
		t.Fatalf("Service = %+v", document.Service)
	}
	if launch.Type != "jar" || launch.Jar != "server.jar" {
		t.Fatalf("launch = %+v", launch)
	}
}

func TestLoadReportsMissingAndUnsupportedManifests(t *testing.T) {
	if _, err := Load(t.TempDir()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() error = %v, want ErrNotFound", err)
	}

	root := t.TempDir()
	writeManifest(t, root, "schema_version = 2\n[service]\ntype = \"minecraft-java\"\n")
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "schema_version 2") {
		t.Fatalf("Load() error = %v, want schema version error", err)
	}
}

func TestDecodeLaunchRejectsUnknownFields(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, `
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
jar = "server.jar"
typo = true
`)
	document, err := Load(root)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	var launch testLaunch
	if err := document.DecodeLaunch(&launch); err == nil || !strings.Contains(err.Error(), "launch.typo") {
		t.Fatalf("DecodeLaunch() error = %v, want unknown field error", err)
	}
}

func TestLoadRejectsUnknownEnvelopeFields(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		field   string
	}{
		{
			name: "top level",
			content: `schema_version = 1
typo = true
[service]
type = "minecraft-java"
[launch]
type = "jar"`,
			field: "typo",
		},
		{
			name: "service",
			content: `schema_version = 1
[service]
type = "minecraft-java"
typo = true
[launch]
type = "jar"`,
			field: "service.typo",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			writeManifest(t, root, test.content)
			if _, err := Load(root); err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("Load() error = %v, want unknown %s error", err, test.field)
			}
		})
	}
}

func TestReplaceConfigurationCreatesManifestAndRejectsStaleRevision(t *testing.T) {
	root := t.TempDir()
	service := Service{Name: "Custom Worker", Type: "custom"}
	launch := struct {
		Command string   `toml:"command"`
		Args    []string `toml:"args"`
	}{Command: "bin/worker", Args: []string{"serve"}}

	document, nextRevision, err := ReplaceConfiguration(root, revision(nil), service, launch)
	if err != nil {
		t.Fatalf("ReplaceConfiguration() error = %v", err)
	}
	if document.Service != service || nextRevision == revision(nil) {
		t.Fatalf("ReplaceConfiguration() = %+v, %q", document, nextRevision)
	}
	loaded, loadedRevision, err := LoadWithRevision(root)
	if err != nil {
		t.Fatalf("LoadWithRevision() error = %v", err)
	}
	if loaded.Service != service || loadedRevision != nextRevision {
		t.Fatalf("LoadWithRevision() = %+v, %q", loaded, loadedRevision)
	}
	if _, _, err := ReplaceConfiguration(root, revision(nil), service, launch); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale ReplaceConfiguration() error = %v, want ErrConflict", err)
	}
}

func writeManifest(t *testing.T, root, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, FileName), []byte(strings.TrimSpace(content)+"\n"), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}
