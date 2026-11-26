//go:build !windows

package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	managedprovider "github.com/tassis/rootlet/internal/provider/minecraft/managed"
	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

type managedRoundTripFunc func(*http.Request) (*http.Response, error)

type gatedReadCloser struct {
	data    []byte
	offset  int
	started chan struct{}
	release chan struct{}
}

func (r *gatedReadCloser) Read(destination []byte) (int, error) {
	if r.offset >= len(r.data) {
		return 0, io.EOF
	}
	if r.offset > 0 {
		<-r.release
	}
	limit := len(r.data)
	if r.offset == 0 {
		limit = len(r.data) / 2
	}
	written := copy(destination, r.data[r.offset:limit])
	r.offset += written
	if r.offset == limit && limit < len(r.data) {
		close(r.started)
	}
	return written, nil
}

func (r *gatedReadCloser) Close() error { return nil }

type installableJavaInventory struct {
	mu        sync.Mutex
	inventory runtimejava.Inventory
	installed runtimejava.Descriptor
	installs  atomic.Int32
}

func (i *installableJavaInventory) LocalInventory(context.Context) (runtimejava.Inventory, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return runtimejava.Inventory{Runtimes: append([]runtimejava.Descriptor{}, i.inventory.Runtimes...)}, nil
}

func (i *installableJavaInventory) Install(_ context.Context, major int) (runtimejava.Descriptor, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.installed.Major != major {
		return runtimejava.Descriptor{}, fmt.Errorf("unexpected Java install %d", major)
	}
	i.installs.Add(1)
	i.inventory.Runtimes = append(i.inventory.Runtimes, i.installed)
	return i.installed, nil
}

func (f managedRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := f(request)
	if response != nil && response.Request == nil {
		response.Request = request
	}
	return response, err
}

func TestManagedJavaPreparationUsesEffectiveAutoMajorAndPreservesExplicitSelection(t *testing.T) {
	declared, providerMajor := 22, 21
	installed := runtimejava.Descriptor{ID: runtimejava.ManagedID(22), Source: runtimejava.SourceManaged, Executable: "/managed/java", Major: 22, Valid: true}
	inventory := &installableJavaInventory{installed: installed}
	manager := &Manager{}
	manager.SetJavaDependencies(Dependencies{JavaInventory: inventory, JavaInstaller: inventory})
	process := &rootletinstance.JavaProcess{MinimumVersion: &declared}

	if err := manager.ensureManagedJavaRuntime(context.Background(), process, &rootletinstance.JavaLocalState{Runtime: "auto"}, &providerMajor); err != nil {
		t.Fatalf("ensureManagedJavaRuntime() error = %v", err)
	}
	if installs := inventory.installs.Load(); installs != 1 {
		t.Fatalf("effective Java installs = %d, want 1", installs)
	}
	if inventory.installed.Major != declared {
		t.Fatalf("installed Java major = %d, want declared effective major %d", inventory.installed.Major, declared)
	}
	if err := manager.ensureManagedJavaRuntime(context.Background(), process, &rootletinstance.JavaLocalState{Runtime: "system:explicit"}, &providerMajor); err != nil {
		t.Fatalf("explicit runtime ensure error = %v", err)
	}
	if installs := inventory.installs.Load(); installs != 1 {
		t.Fatalf("explicit runtime changed install count to %d", installs)
	}
}

func TestJavaInstallationRequiresExplicitCapability(t *testing.T) {
	major := 21
	service := &installableJavaInventory{installed: runtimejava.Descriptor{ID: runtimejava.ManagedID(major), Source: runtimejava.SourceManaged, Major: major, Valid: true}}
	manager, err := NewManagerWithDependencies(t.TempDir(), Dependencies{JavaInventory: service})
	if err != nil {
		t.Fatal(err)
	}
	err = manager.ensureManagedJavaRuntime(context.Background(), &rootletinstance.JavaProcess{MinimumVersion: &major}, &rootletinstance.JavaLocalState{Runtime: "auto"}, nil)
	if !errors.Is(err, errJavaInstallerUnavailable) || service.installs.Load() != 0 {
		t.Fatalf("inventory-only preparation = %v, installs = %d", err, service.installs.Load())
	}
	if err := manager.SetJavaDependencies(Dependencies{JavaInventory: service, JavaInstaller: service}); err != nil {
		t.Fatal(err)
	}
	if err := manager.ensureManagedJavaRuntime(context.Background(), &rootletinstance.JavaProcess{MinimumVersion: &major}, &rootletinstance.JavaLocalState{Runtime: "auto"}, nil); err != nil {
		t.Fatal(err)
	}
	if service.installs.Load() != 1 {
		t.Fatalf("explicit installer calls = %d, want 1", service.installs.Load())
	}
	if err := manager.SetJavaRuntimeInventory(service); err != nil {
		t.Fatal(err)
	}
	if manager.javaInstaller != nil {
		t.Fatal("inventory replacement retained an installer from a previous dependency set")
	}
}

func TestManagedInstallerRejectsExplicitJavaBelowEffectiveRequirement(t *testing.T) {
	minimum, providerMajor := 17, 21
	process := &rootletinstance.JavaProcess{MinimumVersion: &minimum}
	for _, test := range []struct {
		major   int
		wantErr bool
	}{{17, true}, {21, false}, {22, false}} {
		manager := &Manager{}
		manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
			ID: "system:explicit", Source: runtimejava.SourceSystem, Executable: "/java", Major: test.major, Valid: true,
		}}}})
		_, err := manager.resolvePreparedManagedJava(context.Background(), process, &rootletinstance.JavaLocalState{Runtime: "system:explicit"}, &providerMajor)
		if (err != nil) != test.wantErr {
			t.Fatalf("explicit Java %d error = %v, wantErr=%v", test.major, err, test.wantErr)
		}
	}
}

func TestManagedPreparationPlanBlocksUnsupportedPlatform(t *testing.T) {
	manager := mustManager(t, t.TempDir())
	document := instanceconfig.Document{Definition: rootletinstance.Definition{
		Setup:  rootletinstance.Setup{Mode: rootletinstance.SetupManaged},
		Config: gameConfig("1.21.1", "quilt", nil),
	}}
	plan := manager.buildPreparationPlan(context.Background(), document)
	step := preparationPlanStep(plan, "platform-support")
	if step.Decision != "blocked" || !strings.Contains(step.Detail, "not available") {
		t.Fatalf("unsupported platform plan = %#v", plan)
	}
	if step := preparationPlanStep(plan, "installer-execute"); step.ID != "" {
		t.Fatalf("unsupported platform advertised executable installer work: %#v", plan)
	}
}

func TestManagedNeoForgeBundledPreparationCommitsAndDoesNotRerun(t *testing.T) {
	root := t.TempDir()
	installer := filepath.Join(root, "neoforge-installer.jar")
	mustWrite(t, installer, "bundled-installer")
	fixture := filepath.Join(root, "fixture")
	writeManagedNeoForgeOutput(t, fixture, "1.21.1", "21.1.200")
	java := filepath.Join(root, "fake-java")
	mustWrite(t, java, `#!/bin/sh
set -eu
case " $* " in
  *" --installServer "*)
    printf 'run\n' >> neoforge-installer-runs
    cp -R fixture/libraries .
    exit 0
    ;;
esac
printf '%s\n' "$*" > neoforge-launch-args
while IFS= read -r line; do [ "$line" = stop ] && exit 0; done
`)
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
installer="neoforge-installer.jar"
[minecraft-java]
version="1.21.1"
platform="neoforge"
platform_version="21.1.200"
[process.java]
minimum_version=21
jvm_args=[]
args=["nogui"]
`)
	manager := mustManager(t, root)
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:neoforge-java", Source: runtimejava.SourceSystem, Executable: java, Major: 21, Valid: true,
	}}}})
	if step := preparationPlanStep(manager.Instance().PreparationPlan, "installer-execute"); step.Decision != "run" || !strings.Contains(step.Detail, "neoforge") {
		t.Fatalf("NeoForge installer plan = %#v", step)
	}
	if err := manager.Prepare(); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	document, _, err := manager.instanceStore.Load()
	generated := document.Local.Setup.Managed.GeneratedLaunch
	if err != nil || !document.Local.Setup.Managed.Completed || generated == nil || generated.Mode != rootletinstance.JavaModeArgfile || generated.UnixArgsFile == nil || generated.WindowsArgsFile == nil {
		t.Fatalf("prepared NeoForge state = %#v / %v", document.Local.Setup.Managed, err)
	}
	if *generated.UnixArgsFile != "libraries/net/neoforged/neoforge/21.1.200/unix_args.txt" || *generated.WindowsArgsFile != "libraries/net/neoforged/neoforge/21.1.200/win_args.txt" {
		t.Fatalf("generated NeoForge launch = %#v", generated)
	}
	if runs := strings.Count(readTestFile(t, filepath.Join(root, "neoforge-installer-runs")), "run"); runs != 1 {
		t.Fatalf("installer runs after first Prepare = %d", runs)
	}
	if err := manager.Prepare(); err != nil {
		t.Fatalf("completed Prepare() error = %v", err)
	}
	if runs := strings.Count(readTestFile(t, filepath.Join(root, "neoforge-installer-runs")), "run"); runs != 1 {
		t.Fatalf("completed preparation reran installer: %d", runs)
	}
	if err := manager.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("NeoForge Start() error = %v", err)
	}
	stopAndWait(t, manager)
	launchArgs := readTestFile(t, filepath.Join(root, "neoforge-launch-args"))
	if !strings.Contains(launchArgs, "@"+filepath.Join(root, ".rootlet", "staging")) || strings.Contains(launchArgs, filepath.Join(root, filepath.FromSlash(*generated.UnixArgsFile))) {
		t.Fatalf("NeoForge launch did not use the staged argument file: %q", launchArgs)
	}
}

func TestManagedForgeBundledPreparationCommitsAndDoesNotRerun(t *testing.T) {
	root := t.TempDir()
	installer := filepath.Join(root, "forge-installer.jar")
	mustWrite(t, installer, "bundled-installer")
	fixture := filepath.Join(root, "fixture")
	writeManagedForgeOutput(t, fixture, "1.20.1-47.2.0")
	java := filepath.Join(root, "fake-java")
	mustWrite(t, java, `#!/bin/sh
set -eu
case " $* " in
  *" --installServer "*)
    printf 'run\n' >> forge-installer-runs
    cp -R fixture/libraries .
    exit 0
    ;;
esac
printf '%s\n' "$*" > forge-launch-args
while IFS= read -r line; do [ "$line" = stop ] && exit 0; done
`)
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
installer="forge-installer.jar"
[minecraft-java]
version="1.20.1"
platform="forge"
platform_version="1.20.1-47.2.0"
[process.java]
minimum_version=17
jvm_args=[]
args=["nogui"]
`)
	manager := mustManager(t, root)
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:forge-java", Source: runtimejava.SourceSystem, Executable: java, Major: 17, Valid: true,
	}}}})
	if step := preparationPlanStep(manager.Instance().PreparationPlan, "installer-execute"); step.Decision != "run" || !strings.Contains(step.Detail, "forge") {
		t.Fatalf("Forge installer plan = %#v", step)
	}
	if err := manager.Prepare(); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	document, _, err := manager.instanceStore.Load()
	generated := document.Local.Setup.Managed.GeneratedLaunch
	if err != nil || !document.Local.Setup.Managed.Completed || generated == nil || generated.Mode != rootletinstance.JavaModeArgfile || generated.UnixArgsFile == nil || generated.WindowsArgsFile == nil {
		t.Fatalf("prepared Forge state = %#v / %v", document.Local.Setup.Managed, err)
	}
	if *generated.UnixArgsFile != "libraries/net/minecraftforge/forge/1.20.1-47.2.0/unix_args.txt" || *generated.WindowsArgsFile != "libraries/net/minecraftforge/forge/1.20.1-47.2.0/win_args.txt" {
		t.Fatalf("generated Forge launch = %#v", generated)
	}
	if runs := strings.Count(readTestFile(t, filepath.Join(root, "forge-installer-runs")), "run"); runs != 1 {
		t.Fatalf("installer runs after first Prepare = %d", runs)
	}
	if err := manager.Prepare(); err != nil {
		t.Fatalf("completed Prepare() error = %v", err)
	}
	if runs := strings.Count(readTestFile(t, filepath.Join(root, "forge-installer-runs")), "run"); runs != 1 {
		t.Fatalf("completed preparation reran installer: %d", runs)
	}
	if err := manager.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("Forge Start() error = %v", err)
	}
	stopAndWait(t, manager)
	launchArgs := readTestFile(t, filepath.Join(root, "forge-launch-args"))
	if !strings.Contains(launchArgs, "@"+filepath.Join(root, ".rootlet", "staging")) || strings.Contains(launchArgs, filepath.Join(root, filepath.FromSlash(*generated.UnixArgsFile))) {
		t.Fatalf("Forge launch did not use the staged argument file: %q", launchArgs)
	}
}

func TestManagedFabricBundledPreparationCommitsAndDoesNotRerun(t *testing.T) {
	root := t.TempDir()
	installer := filepath.Join(root, "fabric-installer.jar")
	mustWrite(t, installer, "bundled-installer")
	fixture := filepath.Join(root, "fixture")
	writeManagedFabricOutput(t, fixture, "1.21.1", "0.16.9", []byte("server"))
	java := filepath.Join(root, "fake-java")
	mustWrite(t, java, `#!/bin/sh
set -eu
case " $* " in
  *" server "*)
    printf 'run\n' >> installer-runs
    cp fixture/fabric-server-launch.jar .
    cp fixture/server.jar .
    cp -R fixture/libraries .
    exit 0
    ;;
esac
printf '%s\n' "$*" > fabric-launch-args
while IFS= read -r line; do [ "$line" = stop ] && exit 0; done
`)
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
installer="fabric-installer.jar"
[minecraft-java]
version="1.21.1"
platform="fabric"
platform_version="0.16.9"
[process.java]
minimum_version=21
jvm_args=[]
args=["nogui"]
`)
	manager := mustManager(t, root)
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:fabric-java", Source: runtimejava.SourceSystem, Executable: java, Major: 21, Valid: true,
	}}}})
	instance := manager.Instance()
	if step := preparationPlanStep(instance.PreparationPlan, "provider-metadata"); step.Decision != "skip" || !strings.Contains(step.Detail, "bundled") {
		t.Fatalf("bundled provider plan = %#v", step)
	}
	if step := preparationPlanStep(instance.PreparationPlan, "installer-execute"); step.Decision != "run" {
		t.Fatalf("Fabric installer plan = %#v", step)
	}
	if err := manager.Prepare(); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	document, state, err := manager.instanceStore.Load()
	if err != nil || !document.Local.Setup.Managed.Completed || document.Local.Setup.Managed.GeneratedLaunch == nil || document.Local.Setup.Managed.GeneratedLaunch.Jar == nil || *document.Local.Setup.Managed.GeneratedLaunch.Jar != "fabric-server-launch.jar" {
		t.Fatalf("prepared Fabric state = %#v / %#v / %v", document.Local.Setup.Managed, state, err)
	}
	if document.Local.Setup.Managed.InstallerInput.ProviderArtifact != nil || document.Local.Setup.Managed.InstallerInput.SHA256 == nil {
		t.Fatalf("bundled installer authority changed = %#v", document.Local.Setup.Managed.InstallerInput)
	}
	if runs := strings.Count(readTestFile(t, filepath.Join(root, "installer-runs")), "run"); runs != 1 {
		t.Fatalf("installer runs after first Prepare = %d", runs)
	}
	if err := manager.Prepare(); err != nil {
		t.Fatalf("completed Prepare() error = %v", err)
	}
	if runs := strings.Count(readTestFile(t, filepath.Join(root, "installer-runs")), "run"); runs != 1 {
		t.Fatalf("completed preparation reran installer: %d", runs)
	}
	if err := manager.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("Fabric Start() error = %v", err)
	}
	stopAndWait(t, manager)
	launchArgs := readTestFile(t, filepath.Join(root, "fabric-launch-args"))
	if !strings.Contains(launchArgs, "-jar") || !strings.Contains(launchArgs, filepath.Join(".rootlet", "staging", "fabric-")) || strings.Contains(launchArgs, filepath.Join(root, "fabric-server-launch.jar")) {
		t.Fatalf("Fabric launch did not use the staged closure: %q", launchArgs)
	}
}

func TestManagedFabricProviderPreparationLocksSnapshotAndSkipsCompletedResolution(t *testing.T) {
	root := t.TempDir()
	installerBytes := []byte("fabric-provider-installer")
	installerDigest := fmt.Sprintf("%x", sha256.Sum256(installerBytes))
	serverBytes := []byte("fabric-provider-server")
	serverDigest := fmt.Sprintf("%x", sha1.Sum(serverBytes))
	fixture := filepath.Join(root, "fixture")
	writeManagedFabricOutput(t, fixture, "1.21.1", "0.16.9", serverBytes)
	java := filepath.Join(root, "fake-java")
	mustWrite(t, java, "#!/bin/sh\nset -eu\nprintf run\\n >> installer-runs\ncp fixture/fabric-server-launch.jar .\ncp fixture/server.jar .\ncp -R fixture/libraries .\n")
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatal(err)
	}
	versionJSON, _ := json.Marshal(map[string]any{
		"id": "1.21.1", "downloads": map[string]any{"server": map[string]any{
			"url": "https://piston-data.mojang.com/server.jar", "sha1": serverDigest, "size": len(serverBytes),
		}}, "javaVersion": map[string]any{"majorVersion": 21},
	})
	metadataDigest := fmt.Sprintf("%x", sha1.Sum(versionJSON))
	manifest, _ := json.Marshal(map[string]any{"versions": []map[string]any{{
		"id": "1.21.1", "url": "https://piston-meta.mojang.com/version.json", "sha1": metadataDigest,
	}}})
	var requests atomic.Int32
	transport := managedRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests.Add(1)
		switch request.URL.Host + request.URL.Path {
		case "meta.fabricmc.net/v2/versions/loader/1.21.1":
			return managedResponse(http.StatusOK, "application/json", []byte(`[{"loader":{"version":"0.16.9"},"launcherMeta":{"min_java_version":21}}]`)), nil
		case "meta.fabricmc.net/v2/versions/installer":
			return managedResponse(http.StatusOK, "application/json", []byte(`[{"version":"1.0.1","stable":true}]`)), nil
		case "maven.fabricmc.net/net/fabricmc/fabric-installer/1.0.1/fabric-installer-1.0.1.jar.sha256":
			return managedResponse(http.StatusOK, "text/plain", []byte(installerDigest)), nil
		case "piston-meta.mojang.com/mc/game/version_manifest_v2.json":
			return managedResponse(http.StatusOK, "application/json", manifest), nil
		case "piston-meta.mojang.com/version.json":
			return managedResponse(http.StatusOK, "application/json", versionJSON), nil
		case "maven.fabricmc.net/net/fabricmc/fabric-installer/1.0.1/fabric-installer-1.0.1.jar":
			if request.Method == http.MethodHead {
				response := managedResponse(http.StatusOK, "application/java-archive", nil)
				response.ContentLength = int64(len(installerBytes))
				return response, nil
			}
			return managedResponse(http.StatusOK, "application/java-archive", installerBytes), nil
		default:
			t.Fatalf("unexpected provider request %s %s", request.Method, request.URL)
			return nil, nil
		}
	})
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft-java]
version="1.21.1"
platform="fabric"
platform_version="0.16.9"
[process.java]
minimum_version=21
jvm_args=[]
args=[]
`)
	manager := mustManager(t, root)
	cache, err := managedprovider.NewCache(root)
	if err != nil {
		t.Fatal(err)
	}
	manager.SetManagedAcquirer(&managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(transport), Cache: cache, Lock: manager.instanceIO})
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:fabric-java", Source: runtimejava.SourceSystem, Executable: java, Major: 21, Valid: true,
	}}}})
	if err := manager.Prepare(); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	document, _, err := manager.instanceStore.Load()
	if err != nil || document.Local.Setup.Managed.InstallerInput.ProviderArtifact == nil || !strings.HasPrefix(document.Local.Setup.Managed.InstallerInput.ProviderArtifact.ID, "fabric-installer:v1:") || !document.Local.Setup.Managed.Completed {
		t.Fatalf("provider Fabric state = %#v, %v", document.Local.Setup.Managed, err)
	}
	firstRequests := requests.Load()
	if firstRequests == 0 {
		t.Fatal("provider preparation made no requests")
	}
	if err := manager.Prepare(); err != nil {
		t.Fatalf("completed Prepare() error = %v", err)
	}
	if requests.Load() != firstRequests {
		t.Fatalf("completed Fabric preparation repeated provider resolution: %d -> %d", firstRequests, requests.Load())
	}
	if runs := strings.Count(readTestFile(t, filepath.Join(root, "installer-runs")), "run"); runs != 1 {
		t.Fatalf("completed provider preparation reran installer: %d", runs)
	}
	loader := filepath.Join(root, "libraries", "net", "fabricmc", "fabric-loader", "0.16.9", "fabric-loader.jar")
	if err := os.WriteFile(loader, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manager.Prepare(); err == nil {
		t.Fatal("completed Fabric preparation accepted a corrupt launch closure")
	}
	if requests.Load() != firstRequests {
		t.Fatalf("corrupt completed closure triggered mutable provider resolution: %d -> %d", firstRequests, requests.Load())
	}
	if runs := strings.Count(readTestFile(t, filepath.Join(root, "installer-runs")), "run"); runs != 1 {
		t.Fatalf("corrupt completed closure reran installer: %d", runs)
	}
}

func TestManagedFabricInstallerCancellationKillsDescendantAndLeavesRetryableState(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "fabric-installer.jar"), "bundled-installer")
	java := filepath.Join(root, "fake-java")
	mustWrite(t, java, `#!/bin/sh
set -eu
sleep 300 &
child=$!
printf '%s\n' "$child" > fabric-installer-child
touch fabric-installer-started
wait "$child"
`)
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
installer="fabric-installer.jar"
[minecraft-java]
version="1.21.1"
platform="fabric"
platform_version="0.16.9"
[process.java]
minimum_version=21
jvm_args=[]
args=[]
`)
	manager := mustManager(t, root)
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:fabric-java", Source: runtimejava.SourceSystem, Executable: java, Major: 21, Valid: true,
	}}}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- manager.PrepareContext(ctx) }()
	started := filepath.Join(root, "fabric-installer-started")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Fabric installer")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled PrepareContext() error = %v", err)
	}
	document, _, err := manager.instanceStore.Load()
	if err != nil || document.Local.Setup.Managed.Completed || document.Local.Setup.Managed.GeneratedLaunch != nil {
		t.Fatalf("cancelled Fabric state = %#v, %v", document.Local.Setup.Managed, err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(readTestFile(t, filepath.Join(root, "fabric-installer-child"))))
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		err = syscall.Kill(child, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Fabric installer descendant %d survived cancellation: %v", child, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestManagedNeoForgeInstallerCancellationKillsDescendantAndLeavesRetryableState(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "neoforge-installer.jar"), "bundled-installer")
	java := filepath.Join(root, "fake-java")
	mustWrite(t, java, `#!/bin/sh
set -eu
sleep 300 &
child=$!
printf '%s\n' "$child" > neoforge-installer-child
touch neoforge-installer-started
wait "$child"
`)
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
installer="neoforge-installer.jar"
[minecraft-java]
version="1.21.1"
platform="neoforge"
platform_version="21.1.200"
[process.java]
minimum_version=21
jvm_args=[]
args=[]
`)
	manager := mustManager(t, root)
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:neoforge-java", Source: runtimejava.SourceSystem, Executable: java, Major: 21, Valid: true,
	}}}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- manager.PrepareContext(ctx) }()
	started := filepath.Join(root, "neoforge-installer-started")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for NeoForge installer")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled PrepareContext() error = %v", err)
	}
	document, _, err := manager.instanceStore.Load()
	if err != nil || document.Local.Setup.Managed.Completed || document.Local.Setup.Managed.GeneratedLaunch != nil {
		t.Fatalf("cancelled NeoForge state = %#v, %v", document.Local.Setup.Managed, err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(readTestFile(t, filepath.Join(root, "neoforge-installer-child"))))
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		err = syscall.Kill(child, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("NeoForge installer descendant %d survived cancellation: %v", child, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestManagedForgeInstallerCancellationKillsDescendantAndLeavesRetryableState(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "forge-installer.jar"), "bundled-installer")
	java := filepath.Join(root, "fake-java")
	mustWrite(t, java, `#!/bin/sh
set -eu
sleep 300 &
child=$!
printf '%s\n' "$child" > forge-installer-child
touch forge-installer-started
wait "$child"
`)
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
installer="forge-installer.jar"
[minecraft-java]
version="1.20.1"
platform="forge"
platform_version="1.20.1-47.2.0"
[process.java]
minimum_version=17
jvm_args=[]
args=[]
`)
	manager := mustManager(t, root)
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:forge-java", Source: runtimejava.SourceSystem, Executable: java, Major: 17, Valid: true,
	}}}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- manager.PrepareContext(ctx) }()
	started := filepath.Join(root, "forge-installer-started")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Forge installer")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled PrepareContext() error = %v", err)
	}
	document, _, err := manager.instanceStore.Load()
	if err != nil || document.Local.Setup.Managed.Completed || document.Local.Setup.Managed.GeneratedLaunch != nil {
		t.Fatalf("cancelled Forge state = %#v, %v", document.Local.Setup.Managed, err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(readTestFile(t, filepath.Join(root, "forge-installer-child"))))
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		err = syscall.Kill(child, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Forge installer descendant %d survived cancellation: %v", child, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestManagedForgeInstallerTimeoutKillsDescendantAndLeavesRetryableState(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "forge-installer.jar"), "bundled-installer")
	java := filepath.Join(root, "fake-java")
	mustWrite(t, java, `#!/bin/sh
set -eu
sleep 300 &
child=$!
printf '%s\n' "$child" > forge-timeout-child
wait "$child"
`)
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
installer="forge-installer.jar"
[minecraft-java]
version="1.20.1"
platform="forge"
platform_version="1.20.1-47.2.0"
[process.java]
minimum_version=17
jvm_args=[]
args=[]
`)
	manager := mustManager(t, root)
	manager.managedInstallerTimeout = 250 * time.Millisecond
	manager.SetJavaRuntimeInventory(&staticJavaInventory{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: "system:forge-java", Source: runtimejava.SourceSystem, Executable: java, Major: 17, Valid: true,
	}}}})
	if err := manager.PrepareContext(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed out PrepareContext() error = %v", err)
	}
	document, _, err := manager.instanceStore.Load()
	if err != nil || document.Local.Setup.Managed.Completed || document.Local.Setup.Managed.GeneratedLaunch != nil {
		t.Fatalf("timed out Forge state = %#v, %v", document.Local.Setup.Managed, err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(readTestFile(t, filepath.Join(root, "forge-timeout-child"))))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		err = syscall.Kill(child, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Forge installer descendant %d survived timeout: %v", child, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestManagedVanillaPreparationLaunchAndCacheReuse(t *testing.T) {
	root := t.TempDir()
	server := []byte("server-jar")
	serverDigest := fmt.Sprintf("%x", sha1.Sum(server))
	versionJSON, _ := json.Marshal(map[string]any{
		"id": "1.21.1", "downloads": map[string]any{"server": map[string]any{
			"url": "https://piston-data.mojang.com/server.jar", "sha1": serverDigest, "size": len(server),
		}}, "javaVersion": map[string]any{"majorVersion": 21},
	})
	metadataDigest := fmt.Sprintf("%x", sha1.Sum(versionJSON))
	manifest, _ := json.Marshal(map[string]any{"versions": []map[string]any{{
		"id": "1.21.1", "url": "https://piston-meta.mojang.com/version.json", "sha1": metadataDigest,
	}}})
	var requests atomic.Int32
	downloadStarted := make(chan struct{})
	releaseDownload := make(chan struct{})
	var gateFirstDownload atomic.Bool
	gateFirstDownload.Store(true)
	transport := managedRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests.Add(1)
		switch request.URL.Host + request.URL.Path {
		case "piston-meta.mojang.com/mc/game/version_manifest_v2.json":
			return managedResponse(http.StatusOK, "application/json", manifest), nil
		case "piston-meta.mojang.com/version.json":
			return managedResponse(http.StatusOK, "application/json", versionJSON), nil
		case "piston-data.mojang.com/server.jar":
			if request.Method == http.MethodHead {
				response := managedResponse(http.StatusOK, "application/java-archive", nil)
				response.ContentLength = int64(len(server))
				return response, nil
			}
			if gateFirstDownload.CompareAndSwap(true, false) {
				response := managedResponse(http.StatusOK, "application/java-archive", nil)
				response.ContentLength = int64(len(server))
				response.Body = &gatedReadCloser{data: server, started: downloadStarted, release: releaseDownload}
				return response, nil
			}
			return managedResponse(http.StatusOK, "application/java-archive", server), nil
		default:
			t.Fatalf("unexpected provider request %s", request.URL)
			return nil, nil
		}
	})
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft-java]
version="1.21.1"
platform="vanilla"
[process.java]
jvm_args=[]
args=["nogui"]
`)
	java := filepath.Join(root, "java-21")
	mustWrite(t, java, "#!/bin/sh\necho args:$*\nwhile IFS= read -r line; do [ \"$line\" = stop ] && exit 0; done\n")
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatal(err)
	}
	java17 := filepath.Join(root, "java-17")
	mustWrite(t, java17, "#!/bin/sh\ntouch wrong-java\nexit 1\n")
	if err := os.Chmod(java17, 0o700); err != nil {
		t.Fatal(err)
	}
	manager := mustManager(t, root)
	if err := os.Remove(filepath.Join(root, "eula.txt")); err != nil {
		t.Fatal(err)
	}
	cache, _ := managedprovider.NewCache(root)
	manager.SetManagedAcquirer(&managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(transport), Cache: cache, Lock: manager.instanceIO})
	javaInventory := &installableJavaInventory{
		inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{ID: "system:java-17", Source: runtimejava.SourceSystem, Executable: java17, Major: 17, Valid: true}}},
		installed: runtimejava.Descriptor{ID: runtimejava.ManagedID(21), Source: runtimejava.SourceManaged, Executable: java, Major: 21, Valid: true},
	}
	manager.SetJavaDependencies(Dependencies{JavaInventory: javaInventory, JavaInstaller: javaInventory})
	instance := manager.Instance()
	if instance.Deployment.State != "pending" || instance.Deployment.Platform != "vanilla" || instance.Deployment.Version != "1.21.1" {
		t.Fatalf("initial deployment = %#v", instance.Deployment)
	}
	if javaInventory.installs.Load() != 0 {
		t.Fatal("readiness inspection installed Java")
	}
	if readinessState(instance.Readiness, "eula") != "blocked" {
		t.Fatalf("initial readiness = %#v, want blocked EULA", instance.Readiness)
	}
	if readinessIndex(instance.Readiness, "eula") >= readinessIndex(instance.Readiness, "setup") {
		t.Fatalf("readiness order = %#v, want EULA before setup", instance.Readiness)
	}
	if action := readinessAction(instance.Readiness, "setup"); action != "prepare" {
		t.Fatalf("setup readiness action = %q, want prepare", action)
	}
	if state, action := readinessState(instance.Readiness, "launch"), readinessAction(instance.Readiness, "launch"); state != "pending" || action != "" {
		t.Fatalf("unprepared launch readiness = %q/%q, want pending without a duplicate action", state, action)
	}
	if !instance.Configured {
		t.Fatal("unprepared managed instance configured = false, want true for a valid pending launch")
	}
	if step := preparationPlanStep(instance.PreparationPlan, "installer-execute"); step.Decision != "skip" || !strings.Contains(step.Detail, "Vanilla") {
		t.Fatalf("modloader preparation decision = %#v", step)
	}
	if step := preparationPlanStep(instance.PreparationPlan, "java-download"); step.Decision != "conditional" || !strings.Contains(step.Detail, "Provider metadata") {
		t.Fatalf("Java preparation decision = %#v, want provider-dependent installation", step)
	}
	prepareDone := make(chan error, 1)
	go func() { prepareDone <- manager.Prepare() }()
	<-downloadStarted
	var progress RuntimeSnapshot
	deadline := time.Now().Add(2 * time.Second)
	for {
		progress = manager.Runtime()
		if progress.Preparation != nil && preparationProgressStep(progress.Preparation.Steps, "artifact-download").Completed > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for measured download progress")
		}
		time.Sleep(time.Millisecond)
	}
	if progress.Status != "preparing" || progress.Preparation == nil || progress.Preparation.State != "running" || progress.Preparation.CurrentStep != "artifact-download" {
		t.Fatalf("runtime during download = %#v", progress)
	}
	downloadStep := preparationProgressStep(progress.Preparation.Steps, "artifact-download")
	if downloadStep.Completed <= 0 || downloadStep.Total != int64(len(server)) || progress.Preparation.Percent <= 0 || progress.Preparation.Percent >= 100 {
		t.Fatalf("measured preparation progress = %#v / %#v", progress.Preparation, downloadStep)
	}
	close(releaseDownload)
	if err := <-prepareDone; err != nil {
		t.Fatalf("Prepare() before EULA error = %v", err)
	}
	if runtime := manager.Runtime(); runtime.Status != "offline" || runtime.PID != 0 {
		t.Fatalf("runtime after Prepare = %#v, want offline without process", runtime)
	} else if runtime.Preparation == nil || runtime.Preparation.State != "succeeded" || runtime.Preparation.Percent != 100 || runtime.Preparation.CurrentAction != "Preparation complete" {
		t.Fatalf("preparation progress after Prepare = %#v", runtime.Preparation)
	}
	document, _, err := manager.instanceStore.Load()
	if err != nil || !document.Local.Setup.Managed.Completed || document.Local.Setup.Managed.GeneratedLaunch == nil || document.Local.Setup.Managed.InstallerInput.ProviderArtifact == nil {
		t.Fatalf("managed local state after Prepare = %#v, %v", document.Local.Setup.Managed, err)
	}
	if requests.Load() != 4 {
		t.Fatalf("Prepare provider requests = %d, want 4", requests.Load())
	}
	if installs := javaInventory.installs.Load(); installs != 1 {
		t.Fatalf("Prepare Java installs = %d, want 1", installs)
	}
	preparedInstance := manager.Instance()
	if step := preparationPlanStep(preparedInstance.PreparationPlan, "java-download"); step.Decision != "skip" || !strings.Contains(step.Detail, "already available") {
		t.Fatalf("prepared Java decision = %#v, want reuse", step)
	}
	if state, action := readinessState(preparedInstance.Readiness, "setup"), readinessAction(preparedInstance.Readiness, "setup"); state != "ready" || action != "" {
		t.Fatalf("prepared setup readiness = %q/%q, want ready without action", state, action)
	}
	setupDetail := readinessCheck(preparedInstance.Readiness, "setup").Detail
	artifact := document.Local.Setup.Managed.InstallerInput.ProviderArtifact
	if strings.Contains(setupDetail, artifact.ID) || strings.Contains(setupDetail, artifact.Integrity.Value) || !strings.Contains(setupDetail, "locked and verified") {
		t.Fatalf("prepared setup readiness exposed provider authority: %q", setupDetail)
	}
	if strings.Contains(strings.Join(manager.Logs(0).Lines, "\n"), "[Rootlet] Started") {
		t.Fatal("Prepare emitted a process start log")
	}
	if err := manager.Start(); !errors.Is(err, ErrEULANotAccepted) {
		t.Fatalf("Start() before EULA error = %v", err)
	}
	if snapshot := manager.Runtime().Preparation; snapshot == nil || snapshot.Attempt != 1 || snapshot.State != "succeeded" {
		t.Fatalf("EULA-blocked Start changed preparation history: %#v", snapshot)
	}
	if requests.Load() != 4 {
		t.Fatalf("EULA-blocked Start changed provider requests to %d", requests.Load())
	}
	if err := manager.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	stopAndWait(t, manager)
	document, _, err = manager.instanceStore.Load()
	if err != nil || !document.Local.Setup.Managed.Completed || document.Local.Setup.Managed.GeneratedLaunch == nil || document.Local.Setup.Managed.InstallerInput.ProviderArtifact == nil {
		t.Fatalf("managed local state = %#v, %v", document.Local.Setup.Managed, err)
	}
	if instance := manager.Instance(); instance.Launch.JavaVersion != 21 {
		t.Fatalf("effective Java readiness version = %d, want 21", instance.Launch.JavaVersion)
	} else if instance.Deployment.State != "ready" || instance.Deployment.Artifact == nil || instance.Deployment.Artifact.ID == "" || instance.Deployment.GeneratedMode != "jar" {
		t.Fatalf("completed deployment = %#v", instance.Deployment)
	}
	incompatible := document.Local
	incompatible.Java.Runtime = "system:java-17"
	if _, err := resolveJavaDefinition(context.Background(), root, document.Definition, incompatible, runtime.GOOS, manager.localJavaRuntimeInventory(), manager.game.Launch); err == nil || !strings.Contains(err.Error(), "requires Java 21") {
		t.Fatalf("explicit incompatible Java error = %v", err)
	}
	configuration, err := manager.Configuration()
	if err != nil {
		t.Fatal(err)
	}
	sanitizedLocal := *configuration.Local
	sanitizedLocal.Setup = rootletinstance.LocalSetup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedLocalState{}}
	if _, err := manager.UpdateConfiguration(ConfigurationUpdate{ExpectedExists: true, Revision: configuration.Revision, Definition: *configuration.Definition, Local: RuntimeConfiguration{Java: sanitizedLocal.Java, Setup: sanitizedLocal.Setup}}); err != nil {
		t.Fatalf("UpdateConfiguration() with sanitized local state error = %v", err)
	}
	if snapshot := manager.Runtime().Preparation; snapshot != nil {
		t.Fatalf("configuration mutation retained stale preparation history: %#v", snapshot)
	}
	preserved, _, err := manager.instanceStore.Load()
	if err != nil || !preserved.Local.Setup.Managed.Completed || preserved.Local.Setup.Managed.InstallerInput.ProviderArtifact == nil {
		t.Fatalf("managed local authority was not preserved = %#v, %v", preserved.Local.Setup.Managed, err)
	}
	firstRequests := requests.Load()
	if firstRequests != 4 {
		t.Fatalf("provider requests = %d, want 4", firstRequests)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("cached Start() error = %v", err)
	}
	stopAndWait(t, manager)
	if requests.Load() != firstRequests {
		t.Fatalf("completed Vanilla preparation repeated provider requests: %d -> %d", firstRequests, requests.Load())
	}
	if installs := javaInventory.installs.Load(); installs != 1 {
		t.Fatalf("completed Vanilla preparation repeated Java installation: %d", installs)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(*document.Local.Setup.Managed.GeneratedLaunch.Jar)), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("corrupt-cache recovery Start() error = %v", err)
	}
	stopAndWait(t, manager)
	if requests.Load() != firstRequests+1 {
		t.Fatalf("corrupt cache recovery requests = %d, want %d", requests.Load(), firstRequests+1)
	}
	if _, err := os.Stat(filepath.Join(root, "wrong-java")); !os.IsNotExist(err) {
		t.Fatalf("provider Java requirement did not reject Java 17: %v", err)
	}
	logs := strings.Join(manager.Logs(0).Lines, "\n")
	if !strings.Contains(logs, "-jar") || !strings.Contains(logs, "nogui") {
		t.Fatalf("launch logs = %s", logs)
	}
}

func preparationPlanStep(plan []PreparationPlanStep, id string) PreparationPlanStep {
	for _, step := range plan {
		if step.ID == id {
			return step
		}
	}
	return PreparationPlanStep{}
}

func preparationProgressStep(steps []PreparationStepSnapshot, id string) PreparationStepSnapshot {
	for _, step := range steps {
		if step.ID == id {
			return step
		}
	}
	return PreparationStepSnapshot{}
}

func TestManagedVanillaPreparationFailureIsSanitizedAndRetryable(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "instance.toml"), `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft-java]
version="1.21.1"
platform="vanilla"
[process.java]
jvm_args=[]
args=[]
`)
	manager := mustManager(t, root)
	cache, _ := managedprovider.NewCache(root)
	manager.SetManagedAcquirer(&managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(managedRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return managedResponse(http.StatusInternalServerError, "text/plain", []byte("secret provider failure")), nil
	})), Cache: cache, Lock: manager.instanceIO})
	if err := manager.Start(); err == nil {
		t.Fatal("Start() succeeded with provider failure")
	}
	instance := manager.Instance()
	deployment := instance.Deployment
	if deployment.State != "failed" || deployment.PreparationError == "" || strings.Contains(deployment.PreparationError, "secret") || strings.Contains(deployment.PreparationError, "https://") {
		t.Fatalf("failed deployment = %#v", deployment)
	}
	if state, action := readinessState(instance.Readiness, "setup"), readinessAction(instance.Readiness, "setup"); state != "blocked" || action != "prepare" {
		t.Fatalf("failed setup readiness = %q/%q, want blocked/prepare", state, action)
	}
}

func managedResponse(status int, contentType string, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(string(body))), ContentLength: int64(len(body))}
}

func writeManagedFabricOutput(t *testing.T, root, minecraftVersion, loaderVersion string, server []byte) {
	t.Helper()
	loader := filepath.ToSlash(filepath.Join("libraries", "net", "fabricmc", "fabric-loader", loaderVersion, "fabric-loader.jar"))
	intermediary := filepath.ToSlash(filepath.Join("libraries", "net", "fabricmc", "intermediary", minecraftVersion, "intermediary.jar"))
	writeManagedZip(t, filepath.Join(root, filepath.FromSlash(loader)), map[string]string{"fabric.mod.json": fmt.Sprintf(`{"version":%q}`, loaderVersion)})
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, filepath.FromSlash(intermediary))), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(intermediary)), []byte("intermediary"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := "Manifest-Version: 1.0\r\nMain-Class: net.fabricmc.loader.impl.launch.server.FabricServerLauncher\r\nClass-Path: " + loader + " " + intermediary + "\r\n\r\n"
	writeManagedZip(t, filepath.Join(root, "fabric-server-launch.jar"), map[string]string{"META-INF/MANIFEST.MF": manifest})
	if err := os.WriteFile(filepath.Join(root, "server.jar"), server, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeManagedNeoForgeOutput(t *testing.T, root, minecraftVersion, version string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	artifact := "neoforge"
	if minecraftVersion == "1.20.1" {
		artifact = "forge"
	}
	directory := "libraries/net/neoforged/" + artifact + "/" + version
	unix := directory + "/unix_args.txt"
	windows := directory + "/win_args.txt"
	if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(directory)), 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, filepath.FromSlash(unix)), "installer-owned unix arguments")
	mustWrite(t, filepath.Join(root, filepath.FromSlash(windows)), "installer-owned windows arguments")
}

func writeManagedForgeOutput(t *testing.T, root, version string) {
	t.Helper()
	directory := "libraries/net/minecraftforge/forge/" + version
	if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(directory)), 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, filepath.FromSlash(directory+"/unix_args.txt")), "installer-owned Unix arguments")
	mustWrite(t, filepath.Join(root, filepath.FromSlash(directory+"/win_args.txt")), "installer-owned Windows arguments")
}

func writeManagedZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for name, content := range files {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
