package minecraft

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	runtimejava "github.com/tassis/rootlet/internal/java"
	"github.com/tassis/rootlet/internal/manifest"
)

func TestResolveMinecraftJarLaunchBuildsOrderedArguments(t *testing.T) {
	root := t.TempDir()
	java := fakeJavaExecutable(t, root)
	mustWrite(t, filepath.Join(root, "fabric-server-launch.jar"), "jar")
	writeRootletManifest(t, root, withJava(`
schema_version = 1
[service]
name = "Fabric Pack"
type = "minecraft-java"
[launch]
type = "jar"
java_version = 21
initial_memory = "2G"
maximum_memory = "6G"
jvm_args = ["-XX:+UseG1GC", "-Dpack=name with spaces"]
jar = "fabric-server-launch.jar"
server_args = ["nogui", "--demo"]
`, java))

	document, err := manifest.Load(root)
	if err != nil {
		t.Fatalf("manifest.Load() error = %v", err)
	}
	resolved, err := resolveMinecraftLaunchForOS(root, document, runtime.GOOS)
	if err != nil {
		t.Fatalf("resolveMinecraftLaunchForOS() error = %v", err)
	}
	want := []string{"-Xms2G", "-Xmx6G", "-XX:+UseG1GC", "-Dpack=name with spaces", "-jar", "fabric-server-launch.jar", "nogui", "--demo"}
	if !reflect.DeepEqual(resolved.Spec.Args, want) {
		t.Fatalf("Args = %#v, want %#v", resolved.Spec.Args, want)
	}
	if resolved.Spec.Command != java || resolved.Java.Source != "legacy" || resolved.Java.Major != 21 {
		t.Fatalf("resolved legacy Java = %+v, command %q", resolved.Java, resolved.Spec.Command)
	}
}

func TestLaunchConfigJavaRuntimeJSONRoundTrip(t *testing.T) {
	want := LaunchConfig{Type: "jar", JavaRuntime: "managed:temurin-21", JavaVersion: 21, Jar: "server.jar"}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	if !strings.Contains(string(data), `"javaRuntime":"managed:temurin-21"`) || strings.Contains(string(data), `"java_runtime"`) {
		t.Fatalf("JSON = %s", data)
	}
	var got LaunchConfig
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if got.JavaRuntime != want.JavaRuntime || got.JavaVersion != want.JavaVersion {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

func TestNormalizeMinecraftLaunchRejectsJavaAndJavaRuntimeTogether(t *testing.T) {
	_, err := normalizeMinecraftLaunch(LaunchConfig{
		Type: "jar", Java: "/legacy/java", JavaRuntime: "auto", Jar: "server.jar", InitialMemory: "1G", MaximumMemory: "2G",
	})
	if err == nil || !strings.Contains(err.Error(), "cannot both be set") {
		t.Fatalf("normalizeMinecraftLaunch() error = %v", err)
	}
}

func TestResolveJavaRuntimeSelection(t *testing.T) {
	managed17 := runtimejava.Descriptor{ID: runtimejava.ManagedID(17), Source: runtimejava.SourceManaged, Executable: "/managed/17/java", Major: 17, Valid: true}
	managed21 := runtimejava.Descriptor{ID: runtimejava.ManagedID(21), Source: runtimejava.SourceManaged, Executable: "/managed/21/java", Major: 21, Vendor: "Eclipse Adoptium", Version: "21.0.5", Valid: true}
	system21 := runtimejava.Descriptor{ID: "system:local-system21", Source: runtimejava.SourceSystem, Executable: "/system/21/java", Major: 21, Valid: true}
	system25 := runtimejava.Descriptor{ID: "system:local-system25", Source: runtimejava.SourceSystem, Executable: "/system/25/java", Major: 25, Valid: true}
	invalid := runtimejava.Descriptor{ID: runtimejava.ManagedID(25), Source: runtimejava.SourceManaged, Major: 25, Error: "Java executable is missing"}

	tests := []struct {
		name       string
		runtime    string
		minimum    int
		inventory  []runtimejava.Descriptor
		wantID     string
		wantSource string
		wantError  string
	}{
		{name: "explicit managed", runtime: managed21.ID, inventory: []runtimejava.Descriptor{system25, managed21}, wantID: managed21.ID, wantSource: runtimejava.SourceManaged},
		{name: "explicit system", runtime: system21.ID, inventory: []runtimejava.Descriptor{managed21, system21}, wantID: system21.ID, wantSource: runtimejava.SourceSystem},
		{name: "unknown explicit ID", runtime: "managed:temurin-99", inventory: []runtimejava.Descriptor{managed21}, wantError: "was not found"},
		{name: "invalid explicit ID", runtime: invalid.ID, inventory: []runtimejava.Descriptor{invalid}, wantError: "not ready"},
		{name: "auto prefers managed", runtime: "auto", inventory: []runtimejava.Descriptor{system25, managed21}, wantID: managed21.ID, wantSource: runtimejava.SourceManaged},
		{name: "auto falls back to system", runtime: "auto", minimum: 21, inventory: []runtimejava.Descriptor{managed17, system21}, wantID: system21.ID, wantSource: runtimejava.SourceSystem},
		{name: "minimum filters old runtime", runtime: managed17.ID, minimum: 21, inventory: []runtimejava.Descriptor{managed17, system21}, wantError: "Java 21 or newer is required"},
		{name: "no compatible runtime", runtime: "auto", minimum: 21, inventory: []runtimejava.Descriptor{managed17}, wantError: "no compatible local Java runtime"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			provider := &staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: test.inventory}}
			selected, err := resolveJavaRuntime(context.Background(), LaunchConfig{JavaRuntime: test.runtime, JavaVersion: test.minimum}, provider)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("resolveJavaRuntime() error = %v, want %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveJavaRuntime() error = %v", err)
			}
			if selected.ID != test.wantID || selected.Source != test.wantSource {
				t.Fatalf("selected = %+v, want ID %q source %q", selected, test.wantID, test.wantSource)
			}
		})
	}
}

type staticJavaInventory struct {
	inventory runtimejava.Inventory
	err       error
	calls     int
}

func (s *staticJavaInventory) LocalInventory(context.Context) (runtimejava.Inventory, error) {
	s.calls++
	return s.inventory, s.err
}

func TestResolveMinecraftArgfileSelectsPlatformWithoutUserJVMFile(t *testing.T) {
	root := t.TempDir()
	java := fakeJavaExecutable(t, root)
	unix := filepath.Join("libraries", "forge", "unix_args.txt")
	windows := filepath.Join("libraries", "forge", "win_args.txt")
	if err := os.MkdirAll(filepath.Join(root, "libraries", "forge"), 0o700); err != nil {
		t.Fatalf("create libraries: %v", err)
	}
	mustWrite(t, filepath.Join(root, unix), "unix")
	mustWrite(t, filepath.Join(root, windows), "windows")
	writeRootletManifest(t, root, withJava(`
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "argfile"
initial_memory = "1G"
maximum_memory = "4G"
jvm_args = ["-XX:+UseG1GC"]
unix_args_file = "libraries/forge/unix_args.txt"
windows_args_file = "libraries/forge/win_args.txt"
server_args = ["nogui"]
`, java))
	document, err := manifest.Load(root)
	if err != nil {
		t.Fatalf("manifest.Load() error = %v", err)
	}

	unixResolved, err := resolveMinecraftLaunchForOS(root, document, "linux")
	if err != nil {
		t.Fatalf("resolve unix launch: %v", err)
	}
	windowsResolved, err := resolveMinecraftLaunchForOS(root, document, "windows")
	if err != nil {
		t.Fatalf("resolve windows launch: %v", err)
	}
	if got := strings.Join(unixResolved.Spec.Args, "|"); got != "-Xms1G|-Xmx4G|-XX:+UseG1GC|@libraries/forge/unix_args.txt|nogui" {
		t.Fatalf("unix Args = %q", got)
	}
	if got := strings.Join(windowsResolved.Spec.Args, "|"); got != "-Xms1G|-Xmx4G|-XX:+UseG1GC|@libraries/forge/win_args.txt|nogui" {
		t.Fatalf("windows Args = %q", got)
	}
	if strings.Contains(strings.Join(unixResolved.Spec.Args, " "), "user_jvm_args") {
		t.Fatal("argfile launch unexpectedly included user_jvm_args.txt")
	}
}

func TestResolveMinecraftLaunchRejectsUnsafeAndInvalidConfiguration(t *testing.T) {
	root := t.TempDir()
	java := fakeJavaExecutable(t, root)
	outside := filepath.Join(t.TempDir(), "outside.jar")
	mustWrite(t, outside, "jar")
	if err := os.Symlink(outside, filepath.Join(root, "server.jar")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	writeRootletManifest(t, root, withJava(`
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
initial_memory = "8G"
maximum_memory = "4G"
jar = "server.jar"
`, java))
	document, err := manifest.Load(root)
	if err != nil {
		t.Fatalf("manifest.Load() error = %v", err)
	}
	if _, err := resolveMinecraftLaunchForOS(root, document, runtime.GOOS); err == nil || !strings.Contains(err.Error(), "cannot exceed") {
		t.Fatalf("resolve error = %v, want memory error", err)
	}

	writeRootletManifest(t, root, withJava(strings.ReplaceAll(`
schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
initial_memory = "1G"
maximum_memory = "4G"
jar = "server.jar"
`, "unused", "unused"), java))
	document, err = manifest.Load(root)
	if err != nil {
		t.Fatalf("manifest.Load() error = %v", err)
	}
	if _, err := resolveMinecraftLaunchForOS(root, document, runtime.GOOS); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("resolve error = %v, want symlink escape error", err)
	}
}

func fakeJavaExecutable(t *testing.T, root string) string {
	t.Helper()
	name := "fake-java"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(root, name)
	content := "fake"
	if runtime.GOOS != "windows" {
		content = "#!/bin/sh\ncase \"$*\" in *-version*) echo 'java.runtime.version = 21.0.1' >&2; echo 'java.vendor = Test Vendor' >&2; echo 'os.arch = amd64' >&2; exit 0;; esac\n"
	}
	mustWrite(t, path, content)
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatalf("chmod fake Java: %v", err)
	}
	return path
}

func writeRootletManifest(t *testing.T, root, content string) {
	t.Helper()
	mustWrite(t, filepath.Join(root, manifest.FileName), strings.TrimSpace(content)+"\n")
}

func withJava(content, java string) string {
	return strings.Replace(content, "[launch]", "[launch]\njava = "+strconv.Quote(java), 1)
}
