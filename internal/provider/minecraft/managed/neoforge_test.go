package managed

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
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

func TestNeoForgeCoordinateCompatibility(t *testing.T) {
	tests := []struct {
		minecraft  string
		version    string
		coordinate string
		path       string
	}{
		{"1.20.1", "1.20.1-47.1.106", "net.neoforged:forge:1.20.1-47.1.106", "/net/neoforged/forge/1.20.1-47.1.106/forge-1.20.1-47.1.106-installer.jar"},
		{"1.20.2", "20.2.86", "net.neoforged:neoforge:20.2.86", "/net/neoforged/neoforge/20.2.86/neoforge-20.2.86-installer.jar"},
		{"1.21", "21.0.167", "net.neoforged:neoforge:21.0.167", "/net/neoforged/neoforge/21.0.167/neoforge-21.0.167-installer.jar"},
		{"1.21.1", "21.1.200", "net.neoforged:neoforge:21.1.200", "/net/neoforged/neoforge/21.1.200/neoforge-21.1.200-installer.jar"},
	}
	for _, test := range tests {
		t.Run(test.minecraft+"-"+test.version, func(t *testing.T) {
			got, err := neoForgeCoordinateFor(test.minecraft, test.version)
			if err != nil {
				t.Fatal(err)
			}
			if got.Coordinate != test.coordinate || !strings.HasSuffix(got.InstallerURL, test.path) {
				t.Fatalf("neoForgeCoordinateFor() = %#v", got)
			}
		})
	}
	for _, invalid := range []struct{ minecraft, version string }{
		{"1.20.1", "47.1.106"}, {"1.20.2", "20.20.86"}, {"1.21", "21.1.200"}, {"1.19.4", "19.4.1"},
	} {
		if _, err := neoForgeCoordinateFor(invalid.minecraft, invalid.version); !errors.Is(err, ErrPolicy) {
			t.Errorf("neoForgeCoordinateFor(%q, %q) error = %v", invalid.minecraft, invalid.version, err)
		}
	}
}

func TestNeoForgeArtifactSnapshotRoundTrip(t *testing.T) {
	want := NeoForgeSnapshot{
		Minecraft: "1.21.1", Version: "21.1.200", Coordinate: "net.neoforged:neoforge:21.1.200",
		URL: neoForgeMavenRoot + "neoforge/21.1.200/neoforge-21.1.200-installer.jar", SHA256: strings.Repeat("a", 64), JavaMajor: 21, Schema: 1,
	}
	id, err := EncodeNeoForgeArtifactID(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeNeoForgeArtifactID(id)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("DecodeNeoForgeArtifactID() = %#v, %v", got, err)
	}
}

func TestNeoForgeBundledPreparationRecordsCoordinateArgfiles(t *testing.T) {
	root := t.TempDir()
	major := 21
	digest := strings.Repeat("b", 64)
	installer := "installers/neoforge.jar"
	resolution, err := (NeoForgeAdapter{}).Resolve(context.Background(), nil, ResolveRequest{
		Expected: instanceconfig.State{Exists: true, Revision: "r1"}, MinecraftVersion: "1.21.1", PlatformVersion: "21.1.200", JavaMinimum: &major,
		InstallerInput: rootletinstance.InstallerInput{Source: "bundled", Path: &installer, SHA256: &digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	runs := 0
	launch, err := (NeoForgeAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/staged/neoforge.jar",
		Run: func(_ context.Context, command string, arguments []string, directory string) error {
			runs++
			if command != "/java" || directory != root || !reflect.DeepEqual(arguments, []string{"-jar", "/staged/neoforge.jar", "--installServer"}) {
				t.Fatalf("installer command = %q %#v in %q", command, arguments, directory)
			}
			writeNeoForgeArgfiles(t, root, "1.21.1", "21.1.200")
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantUnix := "libraries/net/neoforged/neoforge/21.1.200/unix_args.txt"
	wantWindows := "libraries/net/neoforged/neoforge/21.1.200/win_args.txt"
	if runs != 1 || launch.UnixArgsFile == nil || *launch.UnixArgsFile != wantUnix || launch.WindowsArgsFile == nil || *launch.WindowsArgsFile != wantWindows {
		t.Fatalf("Prepare() = %#v, runs=%d", launch, runs)
	}
}

func TestNeoForgeIncompleteRetryRequiresBothFreshArgfiles(t *testing.T) {
	root := t.TempDir()
	major := 21
	digest := strings.Repeat("d", 64)
	installer := "installers/neoforge.jar"
	resolution, err := (NeoForgeAdapter{}).Resolve(context.Background(), nil, ResolveRequest{
		MinecraftVersion: "1.21.1", PlatformVersion: "21.1.200", JavaMinimum: &major,
		InstallerInput: rootletinstance.InstallerInput{Source: "bundled", Path: &installer, SHA256: &digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeNeoForgeArgfiles(t, root, "1.21.1", "21.1.200")
	_, err = (NeoForgeAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/neoforge.jar",
		Run: func(context.Context, string, []string, string) error { return nil },
	})
	if !errors.Is(err, ErrPolicy) {
		t.Fatalf("unchanged retry error = %v", err)
	}
	paths := filepath.Join(root, "libraries", "net", "neoforged", "neoforge", "21.1.200")
	writeTestFile(t, filepath.Join(paths, "unix_args.txt"), "stale partial Unix arguments")
	_, err = (NeoForgeAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/neoforge.jar",
		Run: func(context.Context, string, []string, string) error {
			if _, err := os.Stat(filepath.Join(paths, "unix_args.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("stale partial output was not cleared: %v", err)
			}
			writeNeoForgeArgfiles(t, root, "1.21.1", "21.1.200")
			return nil
		},
	})
	if err != nil {
		t.Fatalf("partial retry error = %v", err)
	}
}

func TestInspectNeoForgeLaunchUsesOnlyCoordinateArgfiles(t *testing.T) {
	for _, test := range []struct {
		minecraft, version, artifact string
	}{
		{"1.21.1", "21.1.200", "neoforge"},
		{"1.20.1", "1.20.1-47.1.106", "forge"},
	} {
		t.Run(test.artifact, func(t *testing.T) {
			root := t.TempDir()
			writeNeoForgeArgfiles(t, root, test.minecraft, test.version)
			// Managed launch does not require or inspect generated scripts or user_jvm_args.txt.
			snapshot, err := NewNeoForgeDeclaredSnapshot(test.minecraft, test.version, 21)
			if err != nil {
				t.Fatal(err)
			}
			launch, err := InspectNeoForgeLaunch(root, snapshot)
			if err != nil {
				t.Fatal(err)
			}
			base := "libraries/net/neoforged/" + test.artifact + "/" + test.version
			if launch.UnixArgsFile != base+"/unix_args.txt" || launch.WindowsArgsFile != base+"/win_args.txt" {
				t.Fatalf("InspectNeoForgeLaunch() = %#v", launch)
			}
		})
	}
}

func TestInspectNeoForgeLaunchRejectsMissingOrSymlinkedArgfile(t *testing.T) {
	root := t.TempDir()
	snapshot, err := NewNeoForgeDeclaredSnapshot("1.21.1", "21.1.200", 21)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InspectNeoForgeLaunch(root, snapshot); !errors.Is(err, ErrPolicy) {
		t.Fatalf("missing argfile error = %v", err)
	}
	writeNeoForgeArgfiles(t, root, "1.21.1", "21.1.200")
	unix := filepath.Join(root, "libraries/net/neoforged/neoforge/21.1.200/unix_args.txt")
	if err := os.Remove(unix); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "unix_args.txt")
	writeTestFile(t, outside, "outside")
	if err := os.Symlink(outside, unix); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectNeoForgeLaunch(root, snapshot); !errors.Is(err, ErrPolicy) {
		t.Fatalf("symlinked argfile error = %v", err)
	}
	if err := os.Remove(unix); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, unix, "")
	if _, err := InspectNeoForgeLaunch(root, snapshot); !errors.Is(err, ErrPolicy) {
		t.Fatalf("empty argfile error = %v", err)
	}
	if err := os.Truncate(unix, neoForgeArgfileLimit+1); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectNeoForgeLaunch(root, snapshot); !errors.Is(err, ErrPolicy) {
		t.Fatalf("oversized argfile error = %v", err)
	}
}

func TestNeoForgeProviderResolutionLocksSnapshotAndRetrySkipsMetadata(t *testing.T) {
	root := t.TempDir()
	installerBytes := []byte("neoforge-installer")
	installerDigest := fmt.Sprintf("%x", sha256.Sum256(installerBytes))
	serverBytes := []byte("mojang-server")
	serverDigest := fmt.Sprintf("%x", sha1.Sum(serverBytes))
	versionJSON, _ := json.Marshal(map[string]any{
		"id": "1.21.1", "downloads": map[string]any{"server": map[string]any{"url": "https://piston-data.mojang.com/server.jar", "sha1": serverDigest, "size": len(serverBytes)}},
		"javaVersion": map[string]any{"majorVersion": 21},
	})
	metadataDigest := fmt.Sprintf("%x", sha1.Sum(versionJSON))
	manifest, _ := json.Marshal(map[string]any{"versions": []map[string]any{{"id": "1.21.1", "url": "https://piston-meta.mojang.com/version.json", "sha1": metadataDigest}}})
	var requests atomic.Int32
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests.Add(1)
		switch request.URL.Host + request.URL.Path {
		case "maven.neoforged.net/releases/net/neoforged/neoforge/maven-metadata.xml":
			return response(http.StatusOK, "application/xml", `<metadata><versioning><versions><version>21.1.200</version></versions></versioning></metadata>`), nil
		case "maven.neoforged.net/releases/net/neoforged/neoforge/21.1.200/neoforge-21.1.200-installer.jar.sha256":
			return response(http.StatusOK, "text/plain", installerDigest), nil
		case "piston-meta.mojang.com/mc/game/version_manifest_v2.json":
			return response(http.StatusOK, "application/json", string(manifest)), nil
		case "piston-meta.mojang.com/version.json":
			return response(http.StatusOK, "application/json", string(versionJSON)), nil
		case "maven.neoforged.net/releases/net/neoforged/neoforge/21.1.200/neoforge-21.1.200-installer.jar":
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
		Expected: instanceconfig.State{Exists: true, Revision: "r1"}, MinecraftVersion: "1.21.1", PlatformVersion: "21.1.200",
		InstallerInput: rootletinstance.InstallerInput{Source: "provider"},
	}
	first, err := (NeoForgeAdapter{}).Resolve(context.Background(), acquirer, request)
	if err != nil {
		t.Fatal(err)
	}
	firstRequests := requests.Load()
	request.Expected, request.Locked = first.State, &first.Acquisition.Artifact
	second, err := (NeoForgeAdapter{}).Resolve(context.Background(), acquirer, request)
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() != firstRequests || !second.Acquisition.CacheReused {
		t.Fatalf("locked retry = %#v, requests %d -> %d", second, firstRequests, requests.Load())
	}
	request.Completed = true
	completed, err := (NeoForgeAdapter{}).Resolve(context.Background(), acquirer, request)
	if err != nil || completed.Installer != nil || requests.Load() != firstRequests {
		t.Fatalf("completed retry = %#v, %v, requests=%d", completed, err, requests.Load())
	}
}

func TestNeoForgeHistoricalProviderUsesExactForgeCoordinate(t *testing.T) {
	installerDigest := strings.Repeat("c", 64)
	serverBytes := []byte("server")
	serverDigest := fmt.Sprintf("%x", sha1.Sum(serverBytes))
	versionJSON, _ := json.Marshal(map[string]any{
		"id": "1.20.1", "downloads": map[string]any{"server": map[string]any{"url": "https://piston-data.mojang.com/server.jar", "sha1": serverDigest, "size": len(serverBytes)}},
		"javaVersion": map[string]any{"majorVersion": 17},
	})
	metadataDigest := fmt.Sprintf("%x", sha1.Sum(versionJSON))
	manifest, _ := json.Marshal(map[string]any{"versions": []map[string]any{{"id": "1.20.1", "url": "https://piston-meta.mojang.com/version.json", "sha1": metadataDigest}}})
	transport := NewHTTP(roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Host + request.URL.Path {
		case "maven.neoforged.net/releases/net/neoforged/forge/maven-metadata.xml":
			return response(http.StatusOK, "application/xml", `<metadata><versioning><versions><version>1.20.1-47.1.106</version></versions></versioning></metadata>`), nil
		case "maven.neoforged.net/releases/net/neoforged/forge/1.20.1-47.1.106/forge-1.20.1-47.1.106-installer.jar.sha256":
			return response(http.StatusOK, "text/plain", installerDigest), nil
		case "piston-meta.mojang.com/mc/game/version_manifest_v2.json":
			return response(http.StatusOK, "application/json", string(manifest)), nil
		case "piston-meta.mojang.com/version.json":
			return response(http.StatusOK, "application/json", string(versionJSON)), nil
		default:
			t.Fatalf("unexpected request %s", request.URL)
			return nil, nil
		}
	}))
	request := ResolveRequest{MinecraftVersion: "1.20.1", PlatformVersion: "1.20.1-47.1.106", InstallerInput: rootletinstance.InstallerInput{Source: "provider"}}
	coordinate, err := neoForgeCoordinateFor(request.MinecraftVersion, request.PlatformVersion)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, artifact, err := resolveNeoForgeArtifact(context.Background(), transport, request, coordinate)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Coordinate != "net.neoforged:forge:1.20.1-47.1.106" || artifact.Integrity.Value != installerDigest {
		t.Fatalf("historical resolution = %#v / %#v", snapshot, artifact)
	}
}

func writeNeoForgeArgfiles(t *testing.T, root, minecraftVersion, version string) {
	t.Helper()
	coordinate, err := neoForgeCoordinateFor(minecraftVersion, version)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(root, "libraries", "net", "neoforged", coordinate.Artifact, version)
	writeTestFile(t, filepath.Join(base, "unix_args.txt"), "installer-owned unix arguments")
	writeTestFile(t, filepath.Join(base, "win_args.txt"), "installer-owned windows arguments")
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
