//go:build !windows

package minecraft

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
	runtimejava "github.com/tassis/rootlet/internal/java"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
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
	manager.SetJavaRuntimeInventory(inventory)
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

func TestManagedPreparationPlanBlocksUnsupportedPlatform(t *testing.T) {
	manager := &Manager{}
	document := instanceconfig.Document{Definition: rootletinstance.Definition{
		Setup:     rootletinstance.Setup{Mode: rootletinstance.SetupManaged},
		Minecraft: &rootletinstance.MinecraftMetadata{Platform: "fabric", Version: "1.21.1"},
	}}
	plan := manager.buildPreparationPlan(context.Background(), document)
	step := preparationPlanStep(plan, "platform-support")
	if step.Decision != "blocked" || !strings.Contains(step.Detail, "not available") {
		t.Fatalf("unsupported platform plan = %#v", plan)
	}
	if step := preparationPlanStep(plan, "modloader-installer"); step.ID != "" {
		t.Fatalf("unsupported platform advertised executable installer work: %#v", plan)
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
[minecraft]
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
	manager.SetJavaRuntimeInventory(javaInventory)
	instance := manager.Instance()
	if instance.Deployment.State != "pending" || instance.Deployment.Platform != "vanilla" || instance.Deployment.Version != "1.21.1" {
		t.Fatalf("initial deployment = %#v", instance.Deployment)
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
	if step := preparationPlanStep(instance.PreparationPlan, "modloader-installer"); step.Decision != "skip" || !strings.Contains(step.Detail, "Vanilla") {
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
		if progress.Preparation != nil && preparationProgressStep(progress.Preparation.Steps, "server-download").Completed > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for measured download progress")
		}
		time.Sleep(time.Millisecond)
	}
	if progress.Status != "preparing" || progress.Preparation == nil || progress.Preparation.State != "running" || progress.Preparation.CurrentStep != "server-download" {
		t.Fatalf("runtime during download = %#v", progress)
	}
	downloadStep := preparationProgressStep(progress.Preparation.Steps, "server-download")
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
	if _, err := resolveJavaDefinition(context.Background(), root, document.Definition, incompatible, runtime.GOOS, manager.localJavaRuntimeInventory()); err == nil || !strings.Contains(err.Error(), "requires Java 21") {
		t.Fatalf("explicit incompatible Java error = %v", err)
	}
	configuration, err := manager.Configuration()
	if err != nil {
		t.Fatal(err)
	}
	sanitizedLocal := *configuration.Local
	sanitizedLocal.Setup = rootletinstance.LocalSetup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedLocalState{}}
	if _, err := manager.UpdateConfiguration(ConfigurationUpdate{ExpectedExists: true, Revision: configuration.Revision, Definition: *configuration.Definition, Local: sanitizedLocal}); err != nil {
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
[minecraft]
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

func TestMinecraftVersionsCachesSuccessAndReturnsStaleCatalog(t *testing.T) {
	manager := mustManager(t, t.TempDir())
	requests := 0
	transport := managedRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return managedResponse(http.StatusOK, "application/json", []byte(`{"latest":{"release":"1.21.4"},"versions":[{"id":"1.21.4","type":"release"},{"id":"1.20.6","type":"release"}]}`)), nil
		}
		return managedResponse(http.StatusBadGateway, "text/plain", []byte("unavailable")), nil
	})
	manager.SetManagedAcquirer(&managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(transport)})
	first, err := manager.MinecraftVersions(context.Background())
	if err != nil || first.Stale || first.LatestRelease != "1.21.4" {
		t.Fatalf("first catalog = %#v, %v", first, err)
	}
	cached, err := manager.MinecraftVersions(context.Background())
	if err != nil || requests != 1 || cached.Stale {
		t.Fatalf("cached catalog = %#v, requests = %d, err = %v", cached, requests, err)
	}
	manager.versionCatalogAt = time.Now().Add(-versionCatalogTTL - time.Second)
	stale, err := manager.MinecraftVersions(context.Background())
	if err != nil || requests != 2 || !stale.Stale || stale.LatestRelease != first.LatestRelease {
		t.Fatalf("stale catalog = %#v, requests = %d, err = %v", stale, requests, err)
	}
}

func managedResponse(status int, contentType string, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(string(body))), ContentLength: int64(len(body))}
}
