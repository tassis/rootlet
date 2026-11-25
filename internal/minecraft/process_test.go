package minecraft

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
	runtimejava "github.com/tassis/rootlet/internal/java"
)

func TestResolveLocalJavaLaunchUsesExactArgumentOrderAndWarnsForExplicitMinimum(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	minimum := 21
	initial := "1G"
	maximum := "4G"
	jar := "server.jar"
	definition := localJavaDefinition(DriverID, &rootletinstance.JavaProcess{
		Mode: "jar", MinimumVersion: &minimum, InitialHeap: &initial, MaximumHeap: &maximum,
		JVMArgs: []string{"-Dalpha=one", "-Dbeta=two"}, Jar: &jar,
	}, []string{"nogui", "--safe"})
	provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:test", Source: runtimejava.SourceSystem, Executable: "/opt/java/bin/java", Major: 17, Valid: true,
	}}}}

	resolved, err := resolveInstanceDefinitionWithInventoryForOS(context.Background(), root, definition, rootletinstance.LocalState{
		Java: &rootletinstance.JavaLocalState{Runtime: "system:test"},
	}, "linux", provider)
	if err != nil {
		t.Fatalf("resolve local Java launch: %v", err)
	}
	want := []string{"-Dalpha=one", "-Dbeta=two", "-Xms1G", "-Xmx4G", "-jar", filepath.Join(root, "server.jar"), "nogui", "--safe"}
	if !reflect.DeepEqual(resolved.Spec.Args, want) {
		t.Fatalf("args = %#v, want %#v", resolved.Spec.Args, want)
	}
	if len(resolved.Warnings) != 1 || !strings.Contains(resolved.Warnings[0], "below the recommended minimum Java 21") {
		t.Fatalf("warnings = %#v", resolved.Warnings)
	}
}

func TestAutoJavaPrefersExactDeclaredMajorOverNewerRuntime(t *testing.T) {
	minimum := 21
	selected, warning, err := resolveDefinitionJavaRuntime(context.Background(), rootletinstance.JavaProcess{MinimumVersion: &minimum}, rootletinstance.JavaLocalState{Runtime: "auto"}, &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{
		{ID: runtimejava.ManagedID(22), Source: runtimejava.SourceManaged, Major: 22, Valid: true},
		{ID: "system:java-21", Source: runtimejava.SourceSystem, Major: 21, Valid: true},
	}}})
	if err != nil || warning != "" || selected.ID != "system:java-21" {
		t.Fatalf("resolveDefinitionJavaRuntime() = %#v, %q, %v; want exact Java 21", selected, warning, err)
	}
	_, _, err = resolveDefinitionJavaRuntime(context.Background(), rootletinstance.JavaProcess{MinimumVersion: &minimum}, rootletinstance.JavaLocalState{Runtime: "auto"}, &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{
		{ID: runtimejava.ManagedID(22), Source: runtimejava.SourceManaged, Major: 22, Valid: true},
	}}})
	if err == nil || !strings.Contains(err.Error(), "install or discover Java 21") {
		t.Fatalf("resolveDefinitionJavaRuntime() newer-only error = %v, want exact-major guidance", err)
	}
}

func TestPathExecReadinessRequiresUnixExecutablePermission(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatalf("create bin directory: %v", err)
	}
	mustWrite(t, filepath.Join(root, "bin", "server"), "not executable")
	definition := localExecDefinition("bin/server", "stop")
	if _, err := resolveInstanceDefinitionWithInventoryForOS(context.Background(), root, definition, rootletinstance.LocalState{}, "linux", nil); err == nil || !strings.Contains(err.Error(), "not executable") {
		t.Fatalf("resolve error = %v, want executable permission blocker", err)
	}
	if _, err := resolveInstanceDefinitionWithInventoryForOS(context.Background(), root, definition, rootletinstance.LocalState{}, "windows", nil); err != nil {
		t.Fatalf("Windows path resolution unexpectedly required Unix mode bits: %v", err)
	}
}

func TestStartUsesLocalConfigurationAfterPortableSourceChanges(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("test helper uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatalf("create bin directory: %v", err)
	}
	executable := filepath.Join(root, "bin", "server")
	mustWrite(t, executable, "#!/bin/sh\nwhile IFS= read -r line; do [ \"$line\" = quit ] && exit 0; done\n")
	if err := os.Chmod(executable, 0o700); err != nil {
		t.Fatalf("chmod executable: %v", err)
	}
	definition := localExecDefinition("bin/server", "quit")
	saveLocalDefinition(t, root, definition, rootletinstance.LocalState{})
	mustWrite(t, filepath.Join(root, "instance.toml"), "this is no longer valid TOML")

	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("Start() consulted portable source: %v", err)
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	waitForOffline(t, manager)
}

func TestStopUsesSuccessfulStartSnapshotAfterLocalConfigurationBreaks(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("test helper uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatalf("create bin directory: %v", err)
	}
	executable := filepath.Join(root, "bin", "server")
	mustWrite(t, executable, "#!/bin/sh\nwhile IFS= read -r line; do [ \"$line\" = quit ] && exit 0; done\n")
	if err := os.Chmod(executable, 0o700); err != nil {
		t.Fatalf("chmod executable: %v", err)
	}
	saveLocalDefinition(t, root, localExecDefinition("bin/server", "quit"), rootletinstance.LocalState{})
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	mustWrite(t, filepath.Join(root, instanceconfig.DirectoryName, instanceconfig.FileName), `{broken`)
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() reloaded broken local configuration: %v", err)
	}
	waitForOffline(t, manager)
}

func TestMalformedLocalConfigurationBlocksReadinessAndStart(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, instanceconfig.DirectoryName), 0o700); err != nil {
		t.Fatalf("create local directory: %v", err)
	}
	mustWrite(t, filepath.Join(root, instanceconfig.DirectoryName, instanceconfig.FileName), `{broken`)
	mustWrite(t, filepath.Join(root, "instance.toml"), validPortableExecManifest)
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if len(instance.Readiness) != 1 || instance.Readiness[0].ID != "configuration" || instance.Readiness[0].State != "blocked" {
		t.Fatalf("readiness = %+v", instance.Readiness)
	}
	if !instance.Configuration.Exists || len(instance.Configuration.Diagnostics) != 1 || instance.Configuration.Diagnostics[0].Code != "invalid-local-configuration" {
		t.Fatalf("configuration = %+v", instance.Configuration)
	}
	if err := manager.Start(); err == nil || !strings.Contains(err.Error(), "invalid Rootlet instance configuration") {
		t.Fatalf("Start() error = %v, want local JSON parse error", err)
	}
}

func TestInvalidManifestDiagnosticsAreNotReportedAsLocalStateErrors(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "instance.toml"), "schema_version=1\nkind=42\n")
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if instance.Configuration.Exists {
		t.Fatalf("configuration incorrectly reported local state: %+v", instance.Configuration)
	}
	if instance.Initialization.State != "manifest-detected" || instance.Initialization.ManifestValid || len(instance.Initialization.ManifestDiagnostics) == 0 || instance.Initialization.ManifestDiagnostics[0].Code == "invalid-local-configuration" {
		t.Fatalf("manifest initialization = %+v", instance.Initialization)
	}
}

func TestMissingAdoptionInputFailsOnlyOnExplicitImport(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="generic-server"
[setup]
mode="hook"
unix="missing.sh"
args=[]
timeout_seconds=60
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`)
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	instance := manager.Instance()
	if instance.Initialization.State != "manifest-detected" || !instance.Initialization.ManifestValid {
		t.Fatalf("initialization = %+v", instance.Initialization)
	}
	if _, err := manager.BootstrapInstance(instanceconfig.BootstrapRequest{Source: instanceconfig.BootstrapSourceRoot}); err == nil || !strings.Contains(err.Error(), "missing.sh") {
		t.Fatalf("explicit import error = %v", err)
	}
}

func TestInitializedInstanceSnapshotReinspectsOptionalManifest(t *testing.T) {
	root := t.TempDir()
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.BootstrapInstance(instanceconfig.BootstrapRequest{Source: instanceconfig.BootstrapSourceUpload, Content: validPortableExecManifest}); err != nil {
		t.Fatal(err)
	}
	before := manager.Instance()
	if before.Initialization.State != "ready" || before.Initialization.ManifestExists {
		t.Fatalf("initial snapshot = %#v", before.Initialization)
	}
	mustWrite(t, filepath.Join(root, "instance.toml"), validPortableExecManifest)
	withoutInspection := manager.Instance()
	if withoutInspection.Initialization.ManifestExists {
		t.Fatalf("ordinary snapshot unexpectedly inspected optional manifest: %#v", withoutInspection.Initialization)
	}
	after := manager.InstanceWithManifestInspection()
	if after.Initialization.State != "ready" || !after.Initialization.ManifestExists || !after.Initialization.ManifestValid {
		t.Fatalf("reinspected snapshot = %#v", after.Initialization)
	}
	if !after.Configuration.Exists {
		t.Fatal("optional manifest inspection replaced local authority")
	}
}

func TestInitializedInstanceSnapshotReportsOptionalManifestInspectionFailure(t *testing.T) {
	root := t.TempDir()
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.BootstrapInstance(instanceconfig.BootstrapRequest{Source: instanceconfig.BootstrapSourceUpload, Content: validPortableExecManifest}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "instance.toml"), 0o700); err != nil {
		t.Fatal(err)
	}
	snapshot := manager.InstanceWithManifestInspection()
	if snapshot.Initialization.State != "ready" || snapshot.Initialization.ManifestInspectError == "" || snapshot.Initialization.ManifestExists || !snapshot.Configuration.Exists {
		t.Fatalf("inspection failure snapshot = %#v", snapshot.Initialization)
	}
}

func TestStopPoliciesTerminateAndKillOwnedProcessGroups(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("test helper uses a POSIX shell")
	}
	for _, method := range []string{"terminate", "kill"} {
		t.Run(method, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
				t.Fatalf("create bin directory: %v", err)
			}
			executable := filepath.Join(root, "bin", "server")
			mustWrite(t, executable, "#!/bin/sh\ntrap 'exit 0' TERM\nwhile :; do sleep 1; done\n")
			if err := os.Chmod(executable, 0o700); err != nil {
				t.Fatalf("chmod executable: %v", err)
			}
			definition := localExecDefinition("bin/server", "unused")
			definition.Process.Stop = rootletinstance.StopPolicy{Method: method}
			if method == "terminate" {
				definition.Process.Stop.TimeoutSeconds = intPointer(1)
			}
			saveLocalDefinition(t, root, definition, rootletinstance.LocalState{})
			manager, err := NewManager(root)
			if err != nil {
				t.Fatalf("NewManager() error = %v", err)
			}
			if err := manager.Start(); err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			if err := manager.Stop(context.Background()); err != nil {
				t.Fatalf("Stop() error = %v", err)
			}
			waitForOffline(t, manager)
			logs := strings.Join(manager.Logs(0).Lines, "\n")
			if method == "terminate" && !strings.Contains(logs, "Graceful process termination requested") {
				t.Fatalf("terminate logs = %s", logs)
			}
			if method == "kill" && !strings.Contains(logs, "Forced process termination requested") {
				t.Fatalf("kill logs = %s", logs)
			}
		})
	}
}

func TestRepeatedStopSchedulesOneEscalation(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("test helper uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "bin", "server")
	mustWrite(t, executable, "#!/bin/sh\ntrap '' TERM\ntouch ready\nwhile :; do sleep 1; done\n")
	if err := os.Chmod(executable, 0o700); err != nil {
		t.Fatal(err)
	}
	definition := localExecDefinition("bin/server", "unused")
	definition.Process.Stop = rootletinstance.StopPolicy{Method: "terminate", TimeoutSeconds: intPointer(1)}
	saveLocalDefinition(t, root, definition, rootletinstance.LocalState{})
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(root, "ready")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(root, "ready")); err != nil {
		t.Fatalf("server did not become ready: %v", err)
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := manager.Stop(context.Background()); err == nil || !strings.Contains(err.Error(), "stop") {
		t.Fatalf("repeated Stop() error = %v, want stop in progress", err)
	}
	waitForOffline(t, manager)
	logs := strings.Join(manager.Logs(0).Lines, "\n")
	if count := strings.Count(logs, "Graceful process termination requested"); count != 1 {
		t.Fatalf("graceful stop count = %d; logs:\n%s", count, logs)
	}
	if count := strings.Count(logs, "Graceful stop timed out; terminating the server process"); count != 1 {
		t.Fatalf("forced escalation count = %d; logs:\n%s", count, logs)
	}
}

func TestMinecraftCapabilitiesComeFromKindNotJavaFamily(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	jar := "server.jar"
	definition := localJavaDefinition("generic-java", &rootletinstance.JavaProcess{Mode: "jar", JVMArgs: []string{}, Jar: &jar}, []string{})
	saveLocalDefinition(t, root, definition, rootletinstance.LocalState{Java: &rootletinstance.JavaLocalState{Runtime: "system:test"}})
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:test", Source: runtimejava.SourceSystem, Executable: "/java", Major: 21, Valid: true,
	}}}})
	instance := manager.Instance()
	if !instance.Configured || instance.Driver.ID != "generic-java" || containsString(instance.Driver.Capabilities, "configuration") {
		t.Fatalf("instance = %+v", instance)
	}
	if readinessState(instance.Readiness, "eula") != "" || readinessState(instance.Readiness, "server-properties") != "" {
		t.Fatalf("generic Java readiness = %+v", instance.Readiness)
	}
}

func TestStartAndConfigurationMutationShareManagerGate(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	jar := "server.jar"
	definition := localJavaDefinition(DriverID, &rootletinstance.JavaProcess{Mode: "jar", JVMArgs: []string{}, Jar: &jar}, []string{})
	saveLocalDefinition(t, root, definition, rootletinstance.LocalState{Java: &rootletinstance.JavaLocalState{Runtime: "system:test"}})
	provider := &blockingJavaInventory{
		entered: make(chan struct{}), release: make(chan struct{}),
		inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{ID: "system:test", Source: runtimejava.SourceSystem, Executable: "/missing/java", Major: 21, Valid: true}}},
	}
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.SetJavaRuntimeInventory(provider)
	if err := manager.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
	configuration, err := manager.Configuration()
	if err != nil {
		t.Fatalf("Configuration() error = %v", err)
	}
	update := ConfigurationUpdate{ExpectedExists: true, Revision: configuration.Revision, Definition: *configuration.Definition, Local: *configuration.Local}
	startDone := make(chan error, 1)
	go func() { startDone <- manager.Start() }()
	<-provider.entered
	updateDone := make(chan error, 1)
	go func() {
		_, updateErr := manager.UpdateConfiguration(update)
		updateDone <- updateErr
	}()
	select {
	case err := <-updateDone:
		t.Fatalf("configuration mutation passed the Manager gate while Start was resolving: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(provider.release)
	if err := <-startDone; err == nil || !strings.Contains(err.Error(), "start server") {
		t.Fatalf("Start() error = %v, want missing executable failure", err)
	}
	if snapshot := manager.Runtime(); snapshot.Status != "offline" || snapshot.PID != 0 {
		t.Fatalf("failed spawn retained process ownership: %#v", snapshot)
	}
	if err := manager.Stop(context.Background()); err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Fatalf("Stop() after failed spawn error = %v, want no ownership", err)
	}
	select {
	case err := <-updateDone:
		if err != nil {
			t.Fatalf("configuration mutation after failed Start: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("configuration mutation remained blocked after Start returned")
	}
}

func TestBootstrapAndExportOverwriteUseManagerMutationGate(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.instanceMu.Lock()
	confirmDone := make(chan struct{})
	overwriteDone := make(chan struct{})
	go func() {
		_, _ = manager.BootstrapInstance(instanceconfig.BootstrapRequest{Source: instanceconfig.BootstrapSourceUpload, Content: validPortableExecManifest})
		close(confirmDone)
	}()
	go func() {
		_, _ = manager.OverwriteInstanceExport(instanceconfig.ExportOverwriteRequest{})
		close(overwriteDone)
	}()
	for name, done := range map[string]<-chan struct{}{"bootstrap": confirmDone, "export overwrite": overwriteDone} {
		select {
		case <-done:
			t.Fatalf("%s bypassed the Manager mutation gate", name)
		case <-time.After(50 * time.Millisecond):
		}
	}
	manager.instanceMu.Unlock()
	for name, done := range map[string]<-chan struct{}{"bootstrap": confirmDone, "export overwrite": overwriteDone} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatalf("%s remained blocked after releasing the Manager mutation gate", name)
		}
	}
}

func TestResolveBlocksIncompleteHookAndManagedSetup(t *testing.T) {
	root := t.TempDir()
	command := "sh"
	for name, testCase := range map[string]struct {
		definition rootletinstance.Definition
		local      rootletinstance.LocalState
	}{
		"hook": {
			definition: rootletinstance.Definition{
				Kind:    "generic-server",
				Setup:   rootletinstance.Setup{Mode: rootletinstance.SetupHook, Hook: &rootletinstance.HookSetup{Unix: stringPointerIfSet("setup.sh"), Args: []string{}, TimeoutSeconds: 60}},
				Process: rootletinstance.Process{Family: rootletinstance.FamilyExec, Exec: &rootletinstance.ExecProcess{Command: command, Args: []string{}}, Stop: rootletinstance.StopPolicy{Method: "kill"}},
			},
			local: rootletinstance.LocalState{Setup: rootletinstance.LocalSetup{Mode: rootletinstance.SetupHook, Hook: &rootletinstance.HookLocalState{
				Fingerprint: strings.Repeat("a", 64), UnixSHA256: stringPointerIfSet(strings.Repeat("b", 64)),
			}}},
		},
		"managed": {
			definition: rootletinstance.Definition{
				Kind:      rootletinstance.KindMinecraftJava,
				Minecraft: &rootletinstance.MinecraftMetadata{Version: "1.21.1", Platform: "vanilla"},
				Setup:     rootletinstance.Setup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedSetup{}},
				Process:   rootletinstance.Process{Family: rootletinstance.FamilyJava, Java: &rootletinstance.JavaProcess{JVMArgs: []string{}, Args: []string{}}, Stop: rootletinstance.StopPolicy{Method: "kill"}},
			},
			local: rootletinstance.LocalState{
				Java:  &rootletinstance.JavaLocalState{Runtime: "auto"},
				Setup: rootletinstance.LocalSetup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedLocalState{InstallerInput: rootletinstance.InstallerInput{Source: "provider"}}},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := resolveInstanceDefinitionWithInventoryForOS(context.Background(), root, testCase.definition, testCase.local, "linux", nil)
			if !errors.Is(err, ErrSetupIncomplete) {
				t.Fatalf("resolve error = %v, want setup-incomplete failure", err)
			}
			var typed *SetupIncompleteError
			if !errors.As(err, &typed) || typed.Mode != name {
				t.Fatalf("resolve error type = %#v", typed)
			}
		})
	}
}

func TestResolveReportsMissingHostArgfileAsUnsupportedCapability(t *testing.T) {
	unix := "unix_args.txt"
	definition := localJavaDefinition("generic-java", &rootletinstance.JavaProcess{Mode: rootletinstance.JavaModeArgfile, UnixArgsFile: &unix, JVMArgs: []string{}}, []string{})
	provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:test", Source: runtimejava.SourceSystem, Executable: "/java", Major: 21, Valid: true,
	}}}}
	_, err := resolveInstanceDefinitionWithInventoryForOS(context.Background(), t.TempDir(), definition, rootletinstance.LocalState{Java: &rootletinstance.JavaLocalState{Runtime: "system:test"}}, "windows", provider)
	if !errors.Is(err, ErrUnsupportedCapability) {
		t.Fatalf("resolve error = %v, want unsupported capability", err)
	}
}

func TestResolveManagedNeoForgeSelectsHostArgfile(t *testing.T) {
	root := t.TempDir()
	unix, windows := "libraries/net/neoforged/neoforge/21.1.200/unix_args.txt", "libraries/net/neoforged/neoforge/21.1.200/win_args.txt"
	for _, target := range []string{unix, windows} {
		path := filepath.Join(root, filepath.FromSlash(target))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("args"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	minimum := 21
	definition := rootletinstance.Definition{
		Kind:      rootletinstance.KindMinecraftJava,
		Minecraft: &rootletinstance.MinecraftMetadata{Version: "1.21.1", Platform: "neoforge", PlatformVersion: stringPointerIfSet("21.1.200")},
		Setup:     rootletinstance.Setup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedSetup{}},
		Process: rootletinstance.Process{Family: rootletinstance.FamilyJava, Java: &rootletinstance.JavaProcess{
			MinimumVersion: &minimum, JVMArgs: []string{}, Args: []string{"nogui"},
		}},
	}
	local := rootletinstance.LocalState{
		Java: &rootletinstance.JavaLocalState{Runtime: "system:test"},
		Setup: rootletinstance.LocalSetup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedLocalState{
			InstallerInput: rootletinstance.InstallerInput{Source: "bundled"}, Completed: true,
			GeneratedLaunch: &rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeArgfile, UnixArgsFile: &unix, WindowsArgsFile: &windows},
		}},
	}
	provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:test", Source: runtimejava.SourceSystem, Executable: "/java", Major: 21, Valid: true,
	}}}}
	for _, test := range []struct{ goos, target string }{{"linux", unix}, {"windows", windows}} {
		resolved, err := resolveInstanceDefinitionWithInventoryForOS(context.Background(), root, definition, local, test.goos, provider)
		if err != nil {
			t.Fatalf("resolve %s: %v", test.goos, err)
		}
		want := "@" + filepath.Join(root, filepath.FromSlash(test.target))
		if resolved.Target != test.target || !slices.Contains(resolved.Spec.Args, want) {
			t.Fatalf("resolve %s = target %q, args %#v; want %q", test.goos, resolved.Target, resolved.Spec.Args, want)
		}
	}
}

func TestResolveManagedBundledLaunchRejectsJavaBelowDeclaredMinimum(t *testing.T) {
	root := t.TempDir()
	jar := "server.jar"
	mustWrite(t, filepath.Join(root, jar), "server")
	minimum := 21
	definition := rootletinstance.Definition{
		Kind:      rootletinstance.KindMinecraftJava,
		Minecraft: &rootletinstance.MinecraftMetadata{Version: "1.21.1", Platform: "fabric", PlatformVersion: stringPointerIfSet("0.16.9")},
		Setup:     rootletinstance.Setup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedSetup{}},
		Process: rootletinstance.Process{Family: rootletinstance.FamilyJava, Java: &rootletinstance.JavaProcess{
			MinimumVersion: &minimum, JVMArgs: []string{}, Args: []string{},
		}},
	}
	local := rootletinstance.LocalState{
		Java: &rootletinstance.JavaLocalState{Runtime: "system:old"},
		Setup: rootletinstance.LocalSetup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedLocalState{
			InstallerInput: rootletinstance.InstallerInput{Source: "bundled"}, Completed: true,
			GeneratedLaunch: &rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeJar, Jar: &jar},
		}},
	}
	provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:old", Source: runtimejava.SourceSystem, Executable: "/java", Major: 17, Valid: true,
	}}}}
	if _, err := resolveInstanceDefinitionWithInventoryForOS(context.Background(), root, definition, local, "linux", provider); err == nil || !strings.Contains(err.Error(), "managed launch requires Java 21") {
		t.Fatalf("below-minimum managed launch error = %v", err)
	}
}

type blockingJavaInventory struct {
	entered   chan struct{}
	release   chan struct{}
	inventory runtimejava.Inventory
}

func (p *blockingJavaInventory) LocalInventory(context.Context) (runtimejava.Inventory, error) {
	close(p.entered)
	<-p.release
	return p.inventory, nil
}

func localJavaDefinition(kind string, java *rootletinstance.JavaProcess, args []string) rootletinstance.Definition {
	java.Args = nonNilStrings(args)
	java.JVMArgs = nonNilStrings(java.JVMArgs)
	return rootletinstance.Definition{
		Kind:  kind,
		Setup: rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}},
		Process: rootletinstance.Process{
			Family: rootletinstance.FamilyJava, Java: java,
			Stop: rootletinstance.StopPolicy{Method: "stdin", Command: stringPointerIfSet("stop"), TimeoutSeconds: intPointer(1)},
		},
	}
}

func localExecDefinition(command, stopCommand string) rootletinstance.Definition {
	return rootletinstance.Definition{
		Kind:  "generic-server",
		Setup: rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}},
		Process: rootletinstance.Process{
			Family: rootletinstance.FamilyExec, Exec: &rootletinstance.ExecProcess{Command: command, Args: []string{}},
			Stop: rootletinstance.StopPolicy{Method: "stdin", Command: &stopCommand, TimeoutSeconds: intPointer(1)},
		},
	}
}

func saveLocalDefinition(t *testing.T, root string, definition rootletinstance.Definition, local rootletinstance.LocalState) instanceconfig.State {
	t.Helper()
	if local.Setup.Mode == "" {
		local.Setup = rootletinstance.LocalSetup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalLocalState{}}
	}
	store, err := instanceconfig.New(root)
	if err != nil {
		t.Fatalf("instanceconfig.New() error = %v", err)
	}
	state, err := store.Save(instanceconfig.Document{FormatVersion: instanceconfig.FormatVersion, Definition: definition, Local: local}, instanceconfig.State{})
	if err != nil {
		t.Fatalf("save local definition: %v", err)
	}
	return state
}

func waitForOffline(t *testing.T, manager *Manager) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for manager.Runtime().Status != "offline" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if manager.Runtime().Status != "offline" {
		t.Fatal("managed process did not stop before deadline")
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

const validPortableExecManifest = `schema_version = 1
kind = "generic-server"
name = "Portable"
[setup]
mode = "external"
[process.exec]
command = "bin/server"
args = []
[process.stop]
method = "kill"
`
