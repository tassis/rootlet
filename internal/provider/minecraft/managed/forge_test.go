package managed

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

func TestForgeCoordinateCompatibility(t *testing.T) {
	tests := []struct {
		minecraft, version, path string
	}{
		{"1.20.1", "1.20.1-47.2.0", "/net/minecraftforge/forge/1.20.1-47.2.0/forge-1.20.1-47.2.0-installer.jar"},
		{"1.17.1", "1.17.1-37.1.1", "/net/minecraftforge/forge/1.17.1-37.1.1/forge-1.17.1-37.1.1-installer.jar"},
		{"1.21.1", "1.21.1-52.1.0", "/net/minecraftforge/forge/1.21.1-52.1.0/forge-1.21.1-52.1.0-installer.jar"},
	}
	for _, test := range tests {
		t.Run(test.minecraft+"-"+test.version, func(t *testing.T) {
			got, err := forgeCoordinateFor(test.minecraft, test.version)
			if err != nil {
				t.Fatal(err)
			}
			if got.Coordinate != "net.minecraftforge:forge:"+test.version || !strings.HasSuffix(got.InstallerURL, test.path) {
				t.Fatalf("forgeCoordinateFor() = %#v", got)
			}
		})
	}
	for _, invalid := range []struct{ minecraft, version string }{
		{"1.20.1", "47.2.0"},
		{"1.20.1", "1.20.2-47.2.0"},
		{"1.20.1", "1.20.1-recommended"},
		{"1.12.2", "1.12.2-14.23.5.2860"},
		{"1.20.01", "1.20.01-47.2.0"},
		{"../1.20.1", "../1.20.1-47.2.0"},
	} {
		if _, err := forgeCoordinateFor(invalid.minecraft, invalid.version); !errors.Is(err, ErrPolicy) {
			t.Errorf("forgeCoordinateFor(%q, %q) error = %v", invalid.minecraft, invalid.version, err)
		}
	}
}

func TestForgeAdapterIsRegistered(t *testing.T) {
	adapter, ok := AdapterFor("forge")
	if !ok {
		t.Fatal("AdapterFor(forge) is not registered")
	}
	if _, ok := adapter.(ForgeAdapter); !ok {
		t.Fatalf("AdapterFor(forge) = %T", adapter)
	}
}

func TestForgeArtifactSnapshotRoundTrip(t *testing.T) {
	want := ForgeSnapshot{
		Minecraft: "1.20.1", Version: "1.20.1-47.2.0", Coordinate: "net.minecraftforge:forge:1.20.1-47.2.0",
		URL: forgeMavenRoot + "1.20.1-47.2.0/forge-1.20.1-47.2.0-installer.jar", SHA1: strings.Repeat("a", 40), JavaMajor: 17, Schema: 1,
	}
	id, err := EncodeForgeArtifactID(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeForgeArtifactID(id)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("DecodeForgeArtifactID() = %#v, %v", got, err)
	}
	artifact := Artifact{ID: id, URL: want.URL, Integrity: Integrity{Algorithm: IntegritySHA1, Value: want.SHA1}}
	if err := validateLockedForgeArtifact(got, artifact); err != nil {
		t.Fatal(err)
	}
	artifact.Integrity.Value = strings.Repeat("b", 40)
	if err := validateLockedForgeArtifact(got, artifact); !errors.Is(err, ErrPolicy) {
		t.Fatalf("conflicting locked artifact error = %v", err)
	}
}

func TestForgeBundledPreparationRequiresFreshCoordinateArgfiles(t *testing.T) {
	root := t.TempDir()
	major := 17
	digest := strings.Repeat("b", 64)
	installer := "installers/forge.jar"
	resolution, err := (ForgeAdapter{}).Resolve(context.Background(), nil, ResolveRequest{
		Expected: instanceconfig.State{Exists: true, Revision: "r1"}, MinecraftVersion: "1.20.1", PlatformVersion: "1.20.1-47.2.0", JavaMinimum: &major,
		InstallerInput: rootletinstance.InstallerInput{Source: "bundled", Path: &installer, SHA256: &digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	runs := 0
	prepare := func(run CommandRunner) (rootletinstance.GeneratedLaunch, error) {
		return (ForgeAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
			Root: root, JavaExecutable: "/java", InstallerPath: "/staged/forge.jar", Run: run,
		})
	}
	launch, err := prepare(func(_ context.Context, command string, arguments []string, directory string) error {
		runs++
		if command != "/java" || directory != root || !reflect.DeepEqual(arguments, []string{"-jar", "/staged/forge.jar", "--installServer"}) {
			t.Fatalf("installer command = %q %#v in %q", command, arguments, directory)
		}
		writeForgeArgfiles(t, root, "1.20.1-47.2.0", "initial")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantUnix := "libraries/net/minecraftforge/forge/1.20.1-47.2.0/unix_args.txt"
	wantWindows := "libraries/net/minecraftforge/forge/1.20.1-47.2.0/win_args.txt"
	if runs != 1 || launch.UnixArgsFile == nil || *launch.UnixArgsFile != wantUnix || launch.WindowsArgsFile == nil || *launch.WindowsArgsFile != wantWindows {
		t.Fatalf("Prepare() = %#v, runs=%d", launch, runs)
	}
	if _, err := prepare(func(context.Context, string, []string, string) error { return nil }); !errors.Is(err, ErrPolicy) {
		t.Fatalf("unchanged retry error = %v", err)
	}
	writeTestFile(t, filepath.Join(root, filepath.FromSlash(wantUnix)), "stale partial Unix arguments")
	launch, err = prepare(func(context.Context, string, []string, string) error {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(wantUnix))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale Unix argfile was not cleared before retry: %v", err)
		}
		writeForgeArgfiles(t, root, "1.20.1-47.2.0", "recovered")
		return nil
	})
	if err != nil || launch.WindowsArgsFile == nil || *launch.WindowsArgsFile != wantWindows {
		t.Fatalf("partial retry = %#v, %v", launch, err)
	}
}

func TestInspectForgeLaunchUsesSanitizedRealTreeAndIgnoresScripts(t *testing.T) {
	snapshot, err := NewForgeDeclaredSnapshot("1.20.1", "1.20.1-47.2.0", 17)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := InspectForgeLaunch(filepath.Join("testdata", "forge", "tree"), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	base := "libraries/net/minecraftforge/forge/1.20.1-47.2.0"
	if launch.UnixArgsFile != base+"/unix_args.txt" || launch.WindowsArgsFile != base+"/win_args.txt" || launch.Fingerprint == "" {
		t.Fatalf("InspectForgeLaunch() = %#v", launch)
	}
}

func TestInspectForgeLaunchRejectsMissingEscapedAndUnsafeOutput(t *testing.T) {
	snapshot, err := NewForgeDeclaredSnapshot("1.20.1", "1.20.1-47.2.0", 17)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if _, err := InspectForgeLaunch(root, snapshot); !errors.Is(err, ErrPolicy) {
		t.Fatalf("missing argfiles error = %v", err)
	}
	writeForgeArgfiles(t, root, snapshot.Version, "safe")
	unix := filepath.Join(root, filepath.FromSlash(forgeLaunchPaths(snapshot.Version).UnixArgsFile))
	if err := os.Remove(unix); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "unix_args.txt")
	writeTestFile(t, outside, "outside")
	if err := os.Symlink(outside, unix); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectForgeLaunch(root, snapshot); !errors.Is(err, ErrPolicy) {
		t.Fatalf("escaped final symlink error = %v", err)
	}

	root = t.TempDir()
	outsideDirectory := t.TempDir()
	libraries := filepath.Join(root, "libraries")
	if err := os.Symlink(outsideDirectory, libraries); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectForgeLaunch(root, snapshot); !errors.Is(err, ErrPolicy) {
		t.Fatalf("escaped parent symlink error = %v", err)
	}

	root = t.TempDir()
	paths := forgeLaunchPaths(snapshot.Version)
	writeTestFile(t, filepath.Join(root, filepath.FromSlash(paths.UnixArgsFile)), "")
	writeTestFile(t, filepath.Join(root, filepath.FromSlash(paths.WindowsArgsFile)), "Windows arguments")
	if _, err := InspectForgeLaunch(root, snapshot); !errors.Is(err, ErrPolicy) {
		t.Fatalf("empty argfile error = %v", err)
	}
}

func TestForgePreparationRejectsUnsafePreexistingCandidateBeforeExecution(t *testing.T) {
	root := t.TempDir()
	major := 17
	path, digest := "forge.jar", strings.Repeat("c", 64)
	resolution, err := (ForgeAdapter{}).Resolve(context.Background(), nil, ResolveRequest{
		MinecraftVersion: "1.20.1", PlatformVersion: "1.20.1-47.2.0", JavaMinimum: &major,
		InstallerInput: rootletinstance.InstallerInput{Source: "bundled", Path: &path, SHA256: &digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "libraries")); err != nil {
		t.Fatal(err)
	}
	runs := 0
	_, err = (ForgeAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/forge.jar",
		Run: func(context.Context, string, []string, string) error { runs++; return nil },
	})
	if !errors.Is(err, ErrPolicy) || runs != 0 {
		t.Fatalf("unsafe preflight error = %v, runs=%d", err, runs)
	}

	root = t.TempDir()
	unsafeLibrary := filepath.Join(root, "libraries", "unrelated")
	if err := os.MkdirAll(filepath.Dir(unsafeLibrary), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), unsafeLibrary); err != nil {
		t.Fatal(err)
	}
	runs = 0
	resolution.Minecraft, resolution.Platform = "1.20.1", "1.20.1-47.2.0"
	_, err = (ForgeAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/forge.jar",
		Run: func(context.Context, string, []string, string) error { runs++; return nil },
	})
	if !errors.Is(err, ErrPolicy) || runs != 0 {
		t.Fatalf("unsafe unrelated library error = %v, runs=%d", err, runs)
	}
}

func TestForgePreparationRejectsHardlinkedLibraryBeforeExecution(t *testing.T) {
	root := t.TempDir()
	major := 17
	path, digest := "forge.jar", strings.Repeat("d", 64)
	resolution, err := (ForgeAdapter{}).Resolve(context.Background(), nil, ResolveRequest{
		MinecraftVersion: "1.20.1", PlatformVersion: "1.20.1-47.2.0", JavaMinimum: &major,
		InstallerInput: rootletinstance.InstallerInput{Source: "bundled", Path: &path, SHA256: &digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "shared-library.jar")
	writeTestFile(t, outside, "shared")
	linked := filepath.Join(root, "libraries", "shared-library.jar")
	if err := os.MkdirAll(filepath.Dir(linked), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, linked); err != nil {
		t.Skipf("hardlinks are not available: %v", err)
	}
	runs := 0
	_, err = (ForgeAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/forge.jar",
		Run: func(context.Context, string, []string, string) error { runs++; return nil },
	})
	if !errors.Is(err, ErrPolicy) || runs != 0 {
		t.Fatalf("hardlinked library preflight error = %v, runs=%d", err, runs)
	}
}

func TestForgeProviderResolutionLocksExactSHA1AndRetrySkipsMetadata(t *testing.T) {
	root := t.TempDir()
	installerBytes := []byte("forge-installer")
	installerDigest := fmt.Sprintf("%x", sha1.Sum(installerBytes))
	serverBytes := []byte("mojang-server")
	serverDigest := fmt.Sprintf("%x", sha1.Sum(serverBytes))
	versionJSON, _ := json.Marshal(map[string]any{
		"id": "1.20.1", "downloads": map[string]any{"server": map[string]any{"url": "https://piston-data.mojang.com/server.jar", "sha1": serverDigest, "size": len(serverBytes)}},
		"javaVersion": map[string]any{"majorVersion": 17},
	})
	metadataDigest := fmt.Sprintf("%x", sha1.Sum(versionJSON))
	manifest, _ := json.Marshal(map[string]any{"versions": []map[string]any{{"id": "1.20.1", "url": "https://piston-meta.mojang.com/version.json", "sha1": metadataDigest}}})
	var requests atomic.Int32
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests.Add(1)
		switch request.URL.Host + request.URL.Path {
		case "maven.minecraftforge.net/net/minecraftforge/forge/1.20.1-47.2.0/forge-1.20.1-47.2.0-installer.jar.sha1":
			return response(http.StatusOK, "text/plain", installerDigest+"\n"), nil
		case "piston-meta.mojang.com/mc/game/version_manifest_v2.json":
			return response(http.StatusOK, "application/json", string(manifest)), nil
		case "piston-meta.mojang.com/version.json":
			return response(http.StatusOK, "application/json", string(versionJSON)), nil
		case "maven.minecraftforge.net/net/minecraftforge/forge/1.20.1-47.2.0/forge-1.20.1-47.2.0-installer.jar":
			if request.Method == http.MethodHead {
				result := response(http.StatusOK, "application/java-archive", "")
				result.ContentLength = int64(len(installerBytes))
				return result, nil
			}
			return response(http.StatusOK, "application/java-archive", string(installerBytes)), nil
		default:
			t.Fatalf("unexpected request %s %s", request.Method, request.URL)
			return nil, nil
		}
	})
	cache, err := NewCache(root)
	if err != nil {
		t.Fatal(err)
	}
	locker := &fabricLocker{}
	acquirer := &Acquirer{HTTP: NewHTTP(transport), Cache: cache, Lock: locker}
	request := ResolveRequest{
		Expected: instanceconfig.State{Exists: true, Revision: "r1"}, MinecraftVersion: "1.20.1", PlatformVersion: "1.20.1-47.2.0",
		InstallerInput: rootletinstance.InstallerInput{Source: "provider"},
	}
	first, err := (ForgeAdapter{}).Resolve(context.Background(), acquirer, request)
	if err != nil {
		t.Fatal(err)
	}
	if first.Installer == nil || first.Installer.Integrity.Algorithm != IntegritySHA1 || first.Installer.Integrity.Value != installerDigest || first.JavaMajor == nil || *first.JavaMajor != 17 {
		t.Fatalf("provider resolution = %#v", first)
	}
	snapshot, err := DecodeForgeArtifactID(first.Acquisition.Artifact.ID)
	if err != nil || snapshot.Coordinate != "net.minecraftforge:forge:1.20.1-47.2.0" || snapshot.SHA1 != installerDigest {
		t.Fatalf("locked snapshot = %#v, %v", snapshot, err)
	}
	firstRequests := requests.Load()
	request.Expected, request.Locked = first.State, &first.Acquisition.Artifact
	second, err := (ForgeAdapter{}).Resolve(context.Background(), acquirer, request)
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() != firstRequests || !second.Acquisition.CacheReused {
		t.Fatalf("locked retry = %#v, requests %d -> %d", second, firstRequests, requests.Load())
	}
	request.Completed = true
	completed, err := (ForgeAdapter{}).Resolve(context.Background(), acquirer, request)
	if err != nil || completed.Installer != nil || requests.Load() != firstRequests {
		t.Fatalf("completed retry = %#v, %v, requests=%d", completed, err, requests.Load())
	}
}

func TestForgeProviderRejectsRedirectedSHA1Sidecar(t *testing.T) {
	transport := NewHTTP(roundTripFunc(func(request *http.Request) (*http.Response, error) {
		response := response(http.StatusOK, "text/plain", strings.Repeat("a", 40))
		redirected, err := http.NewRequest(http.MethodGet, "https://maven.neoforged.net/redirected.sha1", nil)
		if err != nil {
			t.Fatal(err)
		}
		response.Request = redirected
		return response, nil
	}))
	request := ResolveRequest{MinecraftVersion: "1.20.1", PlatformVersion: "1.20.1-47.2.0", InstallerInput: rootletinstance.InstallerInput{Source: "provider"}}
	coordinate, err := forgeCoordinateFor(request.MinecraftVersion, request.PlatformVersion)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveForgeArtifact(context.Background(), transport, request, coordinate); !errors.Is(err, ErrPolicy) {
		t.Fatalf("redirected SHA-1 sidecar error = %v", err)
	}
}

func TestForgeProvenanceRecordsVerifiedRealInstaller(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "forge", "provenance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var provenance struct {
		CapturedAt       string   `json:"capturedAt"`
		Minecraft        string   `json:"minecraftVersion"`
		Forge            string   `json:"forgeVersion"`
		Coordinate       string   `json:"coordinate"`
		InstallerURL     string   `json:"installerURL"`
		InstallerSHA1URL string   `json:"installerSHA1URL"`
		InstallerSHA1    string   `json:"installerSHA1"`
		InstallerSHA256  string   `json:"installerSHA256"`
		Invocation       []string `json:"invocation"`
		UnixArgsFile     string   `json:"unixArgsFile"`
		WindowsArgsFile  string   `json:"windowsArgsFile"`
	}
	if err := json.Unmarshal(data, &provenance); err != nil {
		t.Fatal(err)
	}
	coordinate, err := forgeCoordinateFor(provenance.Minecraft, provenance.Forge)
	if err != nil {
		t.Fatal(err)
	}
	if provenance.CapturedAt != "2026-11-25" || provenance.Coordinate != coordinate.Coordinate || provenance.InstallerURL != coordinate.InstallerURL || provenance.InstallerSHA1URL != coordinate.InstallerURL+".sha1" || !validDigestString(provenance.InstallerSHA1, sha1.Size) || !validDigestString(provenance.InstallerSHA256, 32) {
		t.Fatalf("invalid Forge provenance = %#v", provenance)
	}
	if !reflect.DeepEqual(provenance.Invocation, []string{"java", "-jar", "forge-1.20.1-47.2.0-installer.jar", "--installServer"}) {
		t.Fatalf("provenance invocation = %#v", provenance.Invocation)
	}
	base := "libraries/net/minecraftforge/forge/1.20.1-47.2.0/"
	if provenance.UnixArgsFile != base+"unix_args.txt" || provenance.WindowsArgsFile != base+"win_args.txt" {
		t.Fatalf("provenance argfiles = %q / %q", provenance.UnixArgsFile, provenance.WindowsArgsFile)
	}
	for _, portable := range []string{provenance.UnixArgsFile, provenance.WindowsArgsFile} {
		if info, err := os.Stat(filepath.Join("testdata", "forge", "tree", filepath.FromSlash(portable))); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("provenance fixture %q is not a regular file: %v", portable, err)
		}
	}
}

func writeForgeArgfiles(t *testing.T, root, version, content string) {
	t.Helper()
	paths := forgeLaunchPaths(version)
	writeTestFile(t, filepath.Join(root, filepath.FromSlash(paths.UnixArgsFile)), content+" Unix arguments")
	writeTestFile(t, filepath.Join(root, filepath.FromSlash(paths.WindowsArgsFile)), content+" Windows arguments")
}
