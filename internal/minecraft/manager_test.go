package minecraft

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	runtimejava "github.com/tassis/rootlet/internal/java"
	rootsettings "github.com/tassis/rootlet/internal/settings"
)

func TestInstanceDiscoversMinecraftRoot(t *testing.T) {
	root := t.TempDir()
	java := fakeJavaExecutable(t, root)
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	mustWrite(t, filepath.Join(root, "forge-installer.jar"), "installer")
	mustWrite(t, filepath.Join(root, "server.properties"), "motd=Test Server\nserver-port=25570\nmax-players=12\n")
	mustWrite(t, filepath.Join(root, "eula.txt"), "eula=true\n")
	writeRootletManifest(t, root, withJava(`
schema_version = 1
[service]
name = "Test Server"
type = "minecraft-java"
[launch]
type = "jar"
jar = "server.jar"
initial_memory = "1G"
maximum_memory = "2G"
`, java))

	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if !instance.Configured || instance.Name != "Test Server" || instance.Launch.Target != "server.jar" {
		t.Fatalf("Instance() = %+v", instance)
	}
	if readinessState(instance.Readiness, "server-properties") != "ready" || readinessState(instance.Readiness, "eula") != "ready" {
		t.Fatalf("root files were not detected: %+v", instance.Readiness)
	}
	if len(instance.Facts) != 2 || instance.Facts[1].Key != "PORT" || instance.Facts[1].Value != "25570" {
		t.Fatalf("instance facts = %+v", instance.Facts)
	}
}

func TestInstanceRCONReadinessUsesConfigurationNotConnection(t *testing.T) {
	root := t.TempDir()
	java := fakeJavaExecutable(t, root)
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	mustWrite(t, filepath.Join(root, "server.properties"), "enable-rcon=true\nrcon.password=secret\nrcon.port=25575\n")
	mustWrite(t, filepath.Join(root, "eula.txt"), "eula=true\n")
	writeRootletManifest(t, root, withJava(`
schema_version = 1
[service]
name = "RCON Server"
type = "minecraft-java"
[launch]
type = "jar"
jar = "server.jar"
`, java))

	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.mu.Lock()
	manager.rcon = RCONStatus{Enabled: true, LastError: "connection refused"}
	manager.mu.Unlock()
	if state := readinessState(manager.Instance().Readiness, "rcon"); state != "ready" {
		t.Fatalf("RCON readiness = %q, want ready for complete configuration", state)
	}

	mustWrite(t, filepath.Join(root, "server.properties"), "enable-rcon=true\nrcon.port=invalid\n")
	if state := readinessState(manager.Instance().Readiness, "rcon"); state != "blocked" {
		t.Fatalf("RCON readiness = %q, want blocked for incomplete configuration", state)
	}

	mustWrite(t, filepath.Join(root, "server.properties"), "enable-rcon=false\n")
	if state := readinessState(manager.Instance().Readiness, "rcon"); state != "inactive" {
		t.Fatalf("RCON readiness = %q, want inactive when disabled", state)
	}
}

func TestLogBufferReturnsIncrementalBatchesAndResetsExpiredCursor(t *testing.T) {
	buffer := newLogBuffer()
	buffer.Append("first")
	first := buffer.After(0)
	if first.Cursor != 1 || first.Reset || len(first.Lines) != 1 || first.Lines[0] != "first" {
		t.Fatalf("first batch = %+v", first)
	}
	buffer.Append("second")
	second := buffer.After(first.Cursor)
	if second.Cursor != 2 || second.Reset || len(second.Lines) != 1 || second.Lines[0] != "second" {
		t.Fatalf("second batch = %+v", second)
	}

	for index := 0; index < maxLogLines; index++ {
		buffer.Append("retained")
	}
	expired := buffer.After(1)
	if !expired.Reset || !expired.HasMore || expired.Cursor != uint64(maxLogBatchLines+2) || len(expired.Lines) != maxLogBatchLines {
		t.Fatalf("expired batch = cursor %d, reset %t, more %t, lines %d", expired.Cursor, expired.Reset, expired.HasMore, len(expired.Lines))
	}
	future := buffer.After(uint64(maxLogLines + 3))
	if !future.Reset || !future.HasMore || len(future.Lines) != maxLogBatchLines {
		t.Fatalf("future cursor batch = cursor %d, reset %t, more %t, lines %d", future.Cursor, future.Reset, future.HasMore, len(future.Lines))
	}
}

func TestLogBufferRetainsBurstWhileClientIsInBackground(t *testing.T) {
	buffer := newLogBuffer()
	buffer.Append("before background")
	cursor := buffer.After(0).Cursor

	const burstLines = 2_000
	for index := range burstLines {
		buffer.Append(fmt.Sprintf("background line %d", index))
	}
	first := buffer.After(cursor)
	if first.Reset || !first.HasMore || first.Cursor != cursor+maxLogBatchLines || len(first.Lines) != maxLogBatchLines {
		t.Fatalf("first background batch = cursor %d, reset %t, more %t, lines %d", first.Cursor, first.Reset, first.HasMore, len(first.Lines))
	}
	second := buffer.After(first.Cursor)
	if second.Reset || second.HasMore || second.Cursor != cursor+burstLines || len(second.Lines) != maxLogBatchLines {
		t.Fatalf("second background batch = cursor %d, reset %t, more %t, lines %d", second.Cursor, second.Reset, second.HasMore, len(second.Lines))
	}
	if first.Lines[0] != "background line 0" || second.Lines[len(second.Lines)-1] != "background line 1999" {
		t.Fatalf("background batch boundaries = %q / %q", first.Lines[0], second.Lines[len(second.Lines)-1])
	}
}

func TestSendCommandRequiresRunningServer(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	if err := manager.SendCommand(context.Background(), "list"); err == nil {
		t.Fatal("SendCommand() error = nil, want not-running error")
	}
}

func TestInstanceAndRuntimeUseEmptyCollections(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	runtime := manager.Runtime()
	logs := manager.Logs(0)
	if instance.Readiness == nil || instance.Facts == nil || instance.Driver.Capabilities == nil || runtime.Players == nil || logs.Lines == nil {
		t.Fatalf("response contains nil collection: instance=%+v runtime=%+v logs=%+v", instance, runtime, logs)
	}
}

func TestInstanceReportsMissingManifestWithoutFailingManager(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if instance.Manifest.Exists || instance.Manifest.Valid || instance.Configured {
		t.Fatalf("Instance() = %+v, want unconfigured missing manifest", instance)
	}
	if len(instance.Readiness) != 1 || instance.Readiness[0].ID != "manifest" || instance.Readiness[0].State != "missing" || instance.Readiness[0].Action != "manifest" {
		t.Fatalf("Readiness = %+v", instance.Readiness)
	}
}

func TestInstanceKeepsValidManifestWhenLaunchIsBlocked(t *testing.T) {
	root := t.TempDir()
	writeRootletManifest(t, root, `
schema_version = 1
[service]
name = "Broken Pack"
type = "minecraft-java"
[launch]
type = "jar"
jar = "missing.jar"
`)
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if !instance.Manifest.Valid || instance.Configured || instance.Launch.Ready {
		t.Fatalf("Instance() = %+v, want valid manifest and blocked launch", instance)
	}
	if instance.Launch.Error == "" {
		t.Fatal("Instance() did not expose the launch validation error")
	}
	if action := readinessAction(instance.Readiness, "launch"); action != "launch" {
		t.Fatalf("launch readiness action = %q, want launch", action)
	}
}

func TestInstanceSettingsPersistManifest(t *testing.T) {
	root := t.TempDir()
	java := fakeJavaExecutable(t, root)
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	writeRootletManifest(t, root, `
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
jar = "server.jar"
initial_memory = "1G"
maximum_memory = "4G"
`)
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	settings, err := manager.InstanceSettings()
	if err != nil {
		t.Fatalf("InstanceSettings() error = %v", err)
	}
	updated, err := manager.UpdateInstanceSettings(InstanceSettingsUpdate{
		Driver: settings.Driver,
		Minecraft: &LaunchConfig{
			Type:          settings.Minecraft.Type,
			Java:          java,
			Jar:           settings.Minecraft.Jar,
			InitialMemory: "2G",
			MaximumMemory: "8G",
			JVMArgs:       settings.Minecraft.JVMArgs,
			ServerArgs:    settings.Minecraft.ServerArgs,
		},
		Revision: settings.Revision,
	})
	if err != nil {
		t.Fatalf("UpdateInstanceSettings() error = %v", err)
	}
	if updated.Minecraft.Java != java || updated.Minecraft.InitialMemory != "2G" || updated.Minecraft.MaximumMemory != "8G" {
		t.Fatalf("updated settings = %+v", updated)
	}
	instance := manager.Instance()
	if !instance.Configured || instance.Launch.InitialMemory != "2G" || instance.Launch.MaximumMemory != "8G" {
		t.Fatalf("Instance() did not apply overrides: %+v", instance.Launch)
	}
	data, err := os.ReadFile(filepath.Join(root, "rootlet.toml"))
	if err != nil {
		t.Fatalf("read rootlet.toml: %v", err)
	}
	if !strings.Contains(string(data), `initial_memory = "2G"`) || !strings.Contains(string(data), `maximum_memory = "8G"`) {
		t.Fatalf("rootlet.toml = %s", data)
	}
}

func TestManagerAutoPrefersManagedJava(t *testing.T) {
	root := t.TempDir()
	java := filepath.Join(root, ".rootlet", "java", "temurin-21", "bin", javaExecutableNameForTest())
	if err := os.MkdirAll(filepath.Dir(java), 0o700); err != nil {
		t.Fatalf("create java directory: %v", err)
	}
	writeProbeJava(t, java, 21, false)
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
	if manager.Instance().Launch.Java != java {
		t.Fatalf("Java = %q, want %q", manager.Instance().Launch.Java, java)
	}
}

func TestManagerReloadsEffectiveManagedJavaDirectory(t *testing.T) {
	root := t.TempDir()
	defaultJava := filepath.Join(root, ".rootlet", "java", "temurin-21", "bin", javaExecutableNameForTest())
	customJava := filepath.Join(root, "shared-java", "temurin-21", "bin", javaExecutableNameForTest())
	writeProbeJava(t, defaultJava, 21, false)
	writeProbeJava(t, customJava, 21, false)
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	writeRootletManifest(t, root, `
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
java_runtime = "managed:temurin-21"
jar = "server.jar"
`)
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	if got := manager.Instance().Launch.Java; got != defaultJava {
		t.Fatalf("default Java = %q, want %q", got, defaultJava)
	}
	store, err := rootsettings.New(root)
	if err != nil {
		t.Fatalf("settings.New() error = %v", err)
	}
	before, err := store.Load()
	if err != nil {
		t.Fatalf("settings.Load() error = %v", err)
	}
	if _, err := store.Update("shared-java", before.Revision); err != nil {
		t.Fatalf("settings.Update() error = %v", err)
	}
	if got := manager.Instance().Launch.Java; got != customJava {
		t.Fatalf("custom Java = %q, want %q", got, customJava)
	}
}

func TestInstanceAndStartUseSameJavaResolver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a POSIX shell")
	}
	root := t.TempDir()
	executable := filepath.Join(root, "managed-java")
	writeProbeJava(t, executable, 21, true)
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	writeRootletManifest(t, root, `
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
java_runtime = "auto"
java_version = 21
jar = "server.jar"
`)
	provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: runtimejava.ManagedID(21), Source: runtimejava.SourceManaged, Executable: executable, Major: 21, Valid: true,
	}}}}
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.SetJavaRuntimeInventory(provider)
	instance := manager.Instance()
	if !instance.Launch.Ready || instance.Launch.Java != executable || instance.Launch.JavaRuntime != runtimejava.ManagedID(21) {
		t.Fatalf("Instance() launch = %+v", instance.Launch)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for manager.Runtime().Status != "offline" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if provider.calls != 2 {
		t.Fatalf("local inventory calls = %d, want one for readiness and one for start", provider.calls)
	}
}

func TestReadinessAndStartReportSameIncompatibleRuntime(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	writeRootletManifest(t, root, `
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
java_runtime = "auto"
java_version = 21
jar = "server.jar"
`)
	provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: runtimejava.ManagedID(17), Source: runtimejava.SourceManaged, Executable: "/java17", Major: 17, Valid: true,
	}}}}
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.SetJavaRuntimeInventory(provider)
	readinessError := manager.Instance().Launch.Error
	startErr := manager.Start()
	if readinessError == "" || startErr == nil || !strings.Contains(startErr.Error(), readinessError) {
		t.Fatalf("readiness/start errors = %q / %v", readinessError, startErr)
	}
}

func TestServerLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a POSIX shell")
	}

	root := t.TempDir()
	argsFile := filepath.Join("libraries", "neoforge", "unix_args.txt")
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(argsFile)), 0o700); err != nil {
		t.Fatalf("create args directory: %v", err)
	}
	mustWrite(t, filepath.Join(root, argsFile), "loader arguments")
	fakeJava := filepath.Join(root, "fake-java")
	mustWrite(t, fakeJava, "#!/bin/sh\necho args:$*\nwhile IFS= read -r line; do\n  echo got:$line\n  [ \"$line\" = stop ] && exit 0\ndone\n")
	if err := os.Chmod(fakeJava, 0o700); err != nil {
		t.Fatalf("chmod fake java: %v", err)
	}
	writeRootletManifest(t, root, withJava(`
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "argfile"
unix_args_file = "libraries/neoforge/unix_args.txt"
initial_memory = "1G"
maximum_memory = "2G"
server_args = ["nogui"]
`, fakeJava))

	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if action := readinessAction(instance.Readiness, "driver"); action != "driver" {
		t.Fatalf("driver readiness action = %q, want driver", action)
	}
	if action := readinessAction(instance.Readiness, "launch"); action != "launch" {
		t.Fatalf("launch readiness action = %q, want launch", action)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if manager.Runtime().Status != "starting" {
		t.Fatalf("status = %q, want starting", manager.Runtime().Status)
	}
	manager.Refresh(context.Background())
	if manager.Runtime().Status != "online" {
		t.Fatalf("status = %q, want online after refresh", manager.Runtime().Status)
	}
	if err := manager.SendCommand(context.Background(), "list"); err != nil {
		t.Fatalf("SendCommand() error = %v", err)
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for manager.Runtime().Status != "offline" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if manager.Runtime().Status != "offline" {
		t.Fatal("server did not stop before the deadline")
	}
	logs := strings.Join(manager.Logs(0).Lines, "\n")
	if !strings.Contains(logs, "args:-Xms1G -Xmx2G @libraries/neoforge/unix_args.txt nogui") || !strings.Contains(logs, "got:list") || !strings.Contains(logs, "got:stop") {
		t.Fatalf("server did not receive commands; logs:\n%s", logs)
	}
}

func TestCustomServerLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a POSIX shell")
	}

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatalf("create working directory: %v", err)
	}
	executable := filepath.Join(root, "custom-server")
	mustWrite(t, executable, "#!/bin/sh\necho args:$*\necho cwd:$(pwd)\nwhile IFS= read -r line; do\n  echo got:$line\n  [ \"$line\" = quit ] && exit 0\ndone\n")
	if err := os.Chmod(executable, 0o700); err != nil {
		t.Fatalf("chmod custom server: %v", err)
	}
	writeRootletManifest(t, root, `
schema_version = 1
[service]
type = "custom"
[launch]
command = "./custom-server"
args = ["serve", "--safe"]
working_directory = "run"
stop_command = "quit"
`)

	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.logs.Append("previous server session")
	previousCursor := manager.Logs(0).Cursor
	if err := manager.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	newSession := manager.Logs(previousCursor)
	if !newSession.Reset || strings.Contains(strings.Join(newSession.Lines, "\n"), "previous server session") {
		t.Fatalf("new server session retained old logs: %+v", newSession)
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for manager.Runtime().Status != "offline" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	logs := strings.Join(manager.Logs(0).Lines, "\n")
	if !strings.Contains(logs, "args:serve --safe") || !strings.Contains(logs, "cwd:"+filepath.Join(root, "run")) || !strings.Contains(logs, "got:quit") {
		t.Fatalf("custom server did not receive its launch contract; logs:\n%s", logs)
	}
}

func readinessState(checks []ReadinessCheck, id string) string {
	for _, check := range checks {
		if check.ID == id {
			return check.State
		}
	}
	return ""
}

func readinessAction(checks []ReadinessCheck, id string) string {
	for _, check := range checks {
		if check.ID == id {
			return check.Action
		}
	}
	return ""
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func javaExecutableNameForTest() string {
	if runtime.GOOS == "windows" {
		return "java.exe"
	}
	return "java"
}

func writeProbeJava(t *testing.T, path string, major int, lifecycle bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create Java directory: %v", err)
	}
	content := "fake"
	if runtime.GOOS != "windows" {
		content = fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *-version*) echo 'java.runtime.version = %d.0.1' >&2; echo 'java.vendor = Test Vendor' >&2; echo 'os.arch = amd64' >&2; exit 0;; esac\n", major)
		if lifecycle {
			content += "echo args:$*\nwhile IFS= read -r line; do [ \"$line\" = stop ] && exit 0; done\n"
		}
	}
	mustWrite(t, path, content)
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatalf("chmod Java: %v", err)
	}
}
