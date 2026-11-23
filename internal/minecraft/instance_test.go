package minecraft

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateInstanceSettingsRequiresOfflineMinecraftDriver(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	writeRootletManifest(t, root, `
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
jar = "server.jar"
`)
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	settings, err := manager.InstanceSettings()
	if err != nil {
		t.Fatalf("InstanceSettings() error = %v", err)
	}
	manager.mu.Lock()
	manager.status = "online"
	manager.mu.Unlock()

	_, err = manager.UpdateInstanceSettings(updateFromSettings(settings))
	if !errors.Is(err, ErrInstanceSettingsLocked) {
		t.Fatalf("UpdateInstanceSettings() error = %v, want ErrInstanceSettingsLocked", err)
	}
}

func TestUnsupportedDriverInstanceSettingsAreReadOnly(t *testing.T) {
	root := t.TempDir()
	writeRootletManifest(t, root, `
schema_version = 1
[service]
type = "factorio"
[launch]
binary = "bin/x64/factorio"
`)
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	settings, err := manager.InstanceSettings()
	if err != nil {
		t.Fatalf("InstanceSettings() error = %v", err)
	}
	if settings.Editable || settings.Driver != "factorio" {
		t.Fatalf("InstanceSettings() = %+v", settings)
	}
	_, err = manager.UpdateInstanceSettings(InstanceSettingsUpdate{Driver: settings.Driver, Revision: settings.Revision})
	if !errors.Is(err, ErrInstanceSettingsReadOnly) {
		t.Fatalf("UpdateInstanceSettings() error = %v, want ErrInstanceSettingsReadOnly", err)
	}
}

func TestUpdateInstanceSettingsRejectsSymlinkedManifest(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "rootlet.toml")
	mustWrite(t, target, `
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
jar = "server.jar"
`)
	if err := os.Symlink(target, filepath.Join(root, "rootlet.toml")); err != nil {
		t.Fatalf("create rootlet.toml symlink: %v", err)
	}
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	settings, err := manager.InstanceSettings()
	if err != nil {
		t.Fatalf("InstanceSettings() error = %v", err)
	}
	update := updateFromSettings(settings)
	update.Minecraft.InitialMemory = "2G"
	_, err = manager.UpdateInstanceSettings(update)
	if err == nil || !strings.Contains(err.Error(), "must not be a symbolic link") {
		t.Fatalf("UpdateInstanceSettings() error = %v, want symlink rejection", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || strings.Contains(string(data), `initial_memory = "2G"`) {
		t.Fatalf("symlink target changed: %v, %s", err, data)
	}
}

func TestUpdateInstanceSettingsRejectsStaleRevision(t *testing.T) {
	root := t.TempDir()
	manifest := `
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
jar = "server.jar"
`
	writeRootletManifest(t, root, manifest)
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	settings, err := manager.InstanceSettings()
	if err != nil {
		t.Fatalf("InstanceSettings() error = %v", err)
	}
	mustWrite(t, filepath.Join(root, "rootlet.toml"), manifest+"# external change\n")
	_, err = manager.UpdateInstanceSettings(updateFromSettings(settings))
	if !errors.Is(err, ErrInstanceSettingsConflict) {
		t.Fatalf("UpdateInstanceSettings() error = %v, want ErrInstanceSettingsConflict", err)
	}
}

func TestInvalidMinecraftLaunchMarksManifestBlockedAndCannotStart(t *testing.T) {
	root := t.TempDir()
	writeRootletManifest(t, root, `
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
jar = "server.jar"
typo = true
`)
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if instance.Manifest.Valid || !strings.Contains(instance.Manifest.Error, "launch.typo") {
		t.Fatalf("Instance() = %+v", instance)
	}
	if err := manager.Start(); err == nil || !strings.Contains(err.Error(), "launch.typo") {
		t.Fatalf("Start() error = %v, want invalid manifest error", err)
	}
}

func TestUpdateInstanceSettingsCreatesCustomManifest(t *testing.T) {
	root := t.TempDir()
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	settings, err := manager.InstanceSettings()
	if err != nil {
		t.Fatalf("InstanceSettings() error = %v", err)
	}
	updated, err := manager.UpdateInstanceSettings(InstanceSettingsUpdate{
		Driver: CustomDriverID,
		Custom: &CustomLaunchConfig{
			Command:          "bin/server",
			Args:             []string{"serve"},
			WorkingDirectory: ".",
			StopCommand:      "quit",
		},
		Revision: settings.Revision,
	})
	if err != nil {
		t.Fatalf("UpdateInstanceSettings() error = %v", err)
	}
	if updated.Driver != CustomDriverID || updated.Custom == nil || updated.Custom.StopCommand != "quit" {
		t.Fatalf("updated settings = %+v", updated)
	}
	data, err := os.ReadFile(filepath.Join(root, "rootlet.toml"))
	if err != nil {
		t.Fatalf("read rootlet.toml: %v", err)
	}
	for _, expected := range []string{`type = "custom"`, `command = "bin/server"`, `stop_command = "quit"`} {
		if !strings.Contains(string(data), expected) {
			t.Fatalf("rootlet.toml missing %q:\n%s", expected, data)
		}
	}
}

func TestUpdateInstanceSettingsPersistsJavaRuntime(t *testing.T) {
	root := t.TempDir()
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	settings, err := manager.InstanceSettings()
	if err != nil {
		t.Fatalf("InstanceSettings() error = %v", err)
	}
	if settings.Minecraft == nil || settings.Minecraft.JavaRuntime != "auto" || settings.Minecraft.Java != "" {
		t.Fatalf("default Minecraft settings = %+v", settings.Minecraft)
	}
	settings.Minecraft.JavaRuntime = "managed:temurin-21"
	settings.Minecraft.JavaVersion = 21
	updated, err := manager.UpdateInstanceSettings(updateFromSettings(settings))
	if err != nil {
		t.Fatalf("UpdateInstanceSettings() error = %v", err)
	}
	if updated.Minecraft.JavaRuntime != "managed:temurin-21" || updated.Minecraft.Java != "" {
		t.Fatalf("updated settings = %+v", updated.Minecraft)
	}
	data, err := os.ReadFile(filepath.Join(root, "rootlet.toml"))
	if err != nil {
		t.Fatalf("read rootlet.toml: %v", err)
	}
	if !strings.Contains(string(data), `java_runtime = "managed:temurin-21"`) || !strings.Contains(string(data), `java_version = 21`) || strings.Contains(string(data), "\njava = ") {
		t.Fatalf("rootlet.toml = %s", data)
	}
	reloaded, err := manager.InstanceSettings()
	if err != nil {
		t.Fatalf("InstanceSettings() reload error = %v", err)
	}
	if reloaded.Minecraft.JavaRuntime != "managed:temurin-21" || reloaded.Minecraft.JavaVersion != 21 {
		t.Fatalf("reloaded settings = %+v", reloaded.Minecraft)
	}
}

func updateFromSettings(settings InstanceSettings) InstanceSettingsUpdate {
	return InstanceSettingsUpdate{
		Driver:    settings.Driver,
		Minecraft: settings.Minecraft,
		Custom:    settings.Custom,
		Revision:  settings.Revision,
	}
}
