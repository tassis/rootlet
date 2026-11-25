package minecraft

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	runtimejava "github.com/tassis/rootlet/internal/java"
	rootsettings "github.com/tassis/rootlet/internal/settings"
)

func TestPublicPreparationErrorSanitizesJavaFailures(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "installer unavailable", err: fmt.Errorf("wrapped: %w", errJavaInstallerUnavailable), want: "automatic installation is unavailable"},
		{name: "install locked", err: fmt.Errorf("wrapped: %w", runtimejava.ErrInstallLocked), want: "Another Java installation is in progress"},
		{name: "integrity", err: &runtimejava.IntegrityError{Message: "/private/archive mismatch"}, want: "failed integrity verification"},
		{name: "external", err: &runtimejava.ExternalError{Op: "download https://private.example", Err: errors.New("token=secret")}, want: "could not be downloaded"},
		{name: "validation", err: &runtimejava.ValidationError{Message: "/private/java failed"}, want: "did not pass local validation"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			message := publicPreparationError(test.err)
			if !strings.Contains(message, test.want) || strings.Contains(message, "private") || strings.Contains(message, "secret") {
				t.Fatalf("publicPreparationError() = %q, want sanitized message containing %q", message, test.want)
			}
		})
	}
}

func TestInstanceDiscoversMinecraftRoot(t *testing.T) {
	root := t.TempDir()
	fakeJavaExecutable(t, root)
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	mustWrite(t, filepath.Join(root, "forge-installer.jar"), "installer")
	mustWrite(t, filepath.Join(root, "server.properties"), "motd=Test Server\nserver-port=25570\nmax-players=12\n")
	mustWrite(t, filepath.Join(root, "eula.txt"), "eula=true\n")
	jar, initial, maximum := "server.jar", "1G", "2G"
	saveJavaTestDefinition(t, root, "Test Server", &rootletinstance.JavaProcess{Mode: "jar", InitialHeap: &initial, MaximumHeap: &maximum, JVMArgs: []string{}, Jar: &jar}, nil, "auto")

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
	fakeJavaExecutable(t, root)
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	mustWrite(t, filepath.Join(root, "server.properties"), "enable-rcon=true\nrcon.password=secret\nrcon.port=25575\n")
	mustWrite(t, filepath.Join(root, "eula.txt"), "eula=true\n")
	jar := "server.jar"
	saveJavaTestDefinition(t, root, "RCON Server", &rootletinstance.JavaProcess{Mode: "jar", JVMArgs: []string{}, Jar: &jar}, nil, "auto")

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
	if check := readinessCheck(manager.Instance().Readiness, "rcon"); check == nil || !check.Optional {
		t.Fatalf("RCON readiness = %#v, want optional launch-independent check", check)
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

func readinessCheck(checks []ReadinessCheck, id string) *ReadinessCheck {
	for index := range checks {
		if checks[index].ID == id {
			return &checks[index]
		}
	}
	return nil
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

func TestPrepareNeverStartsExternalProcess(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "started")
	command := filepath.Join(root, "server")
	mustWrite(t, command, "#!/bin/sh\ntouch \""+marker+"\"\n")
	if err := os.Chmod(command, 0o700); err != nil {
		t.Fatal(err)
	}
	saveLocalDefinition(t, root, localExecDefinition("server", "stop"), rootletinstance.LocalState{})
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Prepare(); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if runtime := manager.Runtime(); runtime.Status != "offline" || runtime.PID != 0 {
		t.Fatalf("Runtime() after Prepare = %+v", runtime)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("Prepare executed the server process: %v", err)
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

func TestInstanceReportsMissingConfigurationWithoutFailingManager(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if instance.Configured {
		t.Fatalf("Instance() = %+v, want unconfigured missing local configuration", instance)
	}
	if len(instance.Readiness) != 1 || instance.Readiness[0].ID != "configuration" || instance.Readiness[0].State != "missing" || instance.Readiness[0].Action != "bootstrap" {
		t.Fatalf("Readiness = %+v", instance.Readiness)
	}
}

func TestInstanceKeepsValidConfigurationWhenLaunchIsBlocked(t *testing.T) {
	root := t.TempDir()
	jar := "missing.jar"
	saveJavaTestDefinition(t, root, "Broken Pack", &rootletinstance.JavaProcess{Mode: "jar", JVMArgs: []string{}, Jar: &jar}, nil, "auto")
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if instance.Configuration.State != ConfigurationValid || instance.Configured || instance.Launch.Ready {
		t.Fatalf("Instance() = %+v, want valid configuration and blocked launch", instance)
	}
	if instance.Launch.Error == "" {
		t.Fatal("Instance() did not expose the launch validation error")
	}
	if action := readinessAction(instance.Readiness, "launch"); action != "configuration" {
		t.Fatalf("launch readiness action = %q, want configuration", action)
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
	jar := "server.jar"
	saveJavaTestDefinition(t, root, "", &rootletinstance.JavaProcess{Mode: "jar", JVMArgs: []string{}, Jar: &jar}, nil, "auto")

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
	jar := "server.jar"
	saveJavaTestDefinition(t, root, "", &rootletinstance.JavaProcess{Mode: "jar", JVMArgs: []string{}, Jar: &jar}, nil, "managed:temurin-21")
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
	jar, minimum := "server.jar", 21
	saveJavaTestDefinition(t, root, "", &rootletinstance.JavaProcess{Mode: "jar", MinimumVersion: &minimum, JVMArgs: []string{}, Jar: &jar}, nil, "auto")
	provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: runtimejava.ManagedID(21), Source: runtimejava.SourceManaged, Executable: executable, Major: 21, Valid: true,
	}}}}
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.SetJavaRuntimeInventory(provider)
	if err := manager.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
	instance := manager.Instance()
	if !instance.Launch.Ready || instance.Launch.Java != executable || instance.Launch.JavaRuntime != runtimejava.ManagedID(21) || instance.Launch.JavaRuntimeSelection != "auto" {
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

func TestInstanceRescansJavaInventoryAfterRuntimeAppears(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	jar, minimum := "server.jar", 21
	saveJavaTestDefinition(t, root, "", &rootletinstance.JavaProcess{Mode: "jar", MinimumVersion: &minimum, JVMArgs: []string{}, Jar: &jar}, nil, "auto")
	provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{}}}
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.SetJavaRuntimeInventory(provider)
	if instance := manager.Instance(); instance.Launch.Ready || !strings.Contains(instance.Launch.Error, "no compatible local Java runtime") {
		t.Fatalf("Instance() before Java appears = %+v", instance.Launch)
	}
	provider.inventory = runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:existing-java", Source: runtimejava.SourceSystem, Executable: "/existing/java", Major: 21, Valid: true,
	}}}
	if instance := manager.Instance(); !instance.Launch.Ready || instance.Launch.JavaRuntime != "system:existing-java" {
		t.Fatalf("Instance() after Java appears = %+v, want rediscovered existing runtime", instance.Launch)
	}
	if provider.calls != 2 {
		t.Fatalf("local inventory calls = %d, want a fresh scan for each readiness request", provider.calls)
	}
}

func TestReadinessAndStartReportSameIncompatibleRuntime(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	jar, minimum := "server.jar", 21
	saveJavaTestDefinition(t, root, "", &rootletinstance.JavaProcess{Mode: "jar", MinimumVersion: &minimum, JVMArgs: []string{}, Jar: &jar}, nil, "auto")
	provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: runtimejava.ManagedID(17), Source: runtimejava.SourceManaged, Executable: "/java17", Major: 17, Valid: true,
	}}}}
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.SetJavaRuntimeInventory(provider)
	if err := manager.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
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
	initial, maximum, unixArgs := "1G", "2G", "libraries/neoforge/unix_args.txt"
	saveJavaTestDefinition(t, root, "", &rootletinstance.JavaProcess{Mode: "argfile", InitialHeap: &initial, MaximumHeap: &maximum, JVMArgs: []string{}, UnixArgsFile: &unixArgs}, []string{"nogui"}, "managed:temurin-21")

	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: runtimejava.ManagedID(21), Source: runtimejava.SourceManaged, Executable: fakeJava, Major: 21, Valid: true,
	}}}})
	if err := manager.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
	instance := manager.Instance()
	if action := readinessAction(instance.Readiness, "configuration"); action != "configuration" {
		t.Fatalf("configuration readiness action = %q, want configuration", action)
	}
	if action := readinessAction(instance.Readiness, "launch"); action != "configuration" {
		t.Fatalf("launch readiness action = %q, want configuration", action)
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
	if !strings.Contains(logs, "args:-Xms1G -Xmx2G @"+filepath.Join(root, filepath.FromSlash(preparationStagingDirectory), "target-")) || !strings.Contains(logs, ".txt nogui") || !strings.Contains(logs, "got:list") || !strings.Contains(logs, "got:stop") {
		t.Fatalf("server did not receive commands; logs:\n%s", logs)
	}
}

func TestCustomServerLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a POSIX shell")
	}

	root := t.TempDir()
	executable := filepath.Join(root, "custom-server")
	mustWrite(t, executable, "#!/bin/sh\necho args:$*\necho cwd:$(pwd)\nwhile IFS= read -r line; do\n  echo got:$line\n  [ \"$line\" = quit ] && exit 0\ndone\n")
	if err := os.Chmod(executable, 0o700); err != nil {
		t.Fatalf("chmod custom server: %v", err)
	}
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	definition := localExecDefinition("custom-server", "quit")
	definition.Process.Exec.Args = []string{"serve", "--safe"}
	saveLocalDefinition(t, root, definition, rootletinstance.LocalState{})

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
	if !strings.Contains(logs, "args:serve --safe") || !strings.Contains(logs, "cwd:"+root) || !strings.Contains(logs, "got:quit") {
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

func readinessIndex(checks []ReadinessCheck, id string) int {
	for index, check := range checks {
		if check.ID == id {
			return index
		}
	}
	return len(checks)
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

func fakeJavaExecutable(t *testing.T, root string) string {
	t.Helper()
	path := filepath.Join(root, javaExecutableNameForTest())
	writeProbeJava(t, path, 21, false)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	return path
}

func saveJavaTestDefinition(t *testing.T, root, name string, java *rootletinstance.JavaProcess, args []string, runtimeID string) {
	t.Helper()
	args = nonNilStrings(args)
	definition := localJavaDefinition(DriverID, java, args)
	definition.Name = stringPointerIfSet(name)
	saveLocalDefinition(t, root, definition, rootletinstance.LocalState{Java: &rootletinstance.JavaLocalState{Runtime: runtimeID}})
}

type staticJavaInventory struct {
	inventory runtimejava.Inventory
	calls     int
}

func (p *staticJavaInventory) LocalInventory(context.Context) (runtimejava.Inventory, error) {
	p.calls++
	return p.inventory, nil
}
