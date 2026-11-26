package managed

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
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

type fabricLocker struct {
	artifact Artifact
	state    instanceconfig.State
}

func (l *fabricLocker) LockProviderArtifact(expected instanceconfig.State, candidate Artifact) (Artifact, instanceconfig.State, bool, error) {
	if l.artifact.ID != "" {
		return l.artifact, l.state, true, nil
	}
	l.artifact = candidate
	l.state = instanceconfig.State{Exists: true, Revision: expected.Revision + "-locked"}
	return candidate, l.state, false, nil
}

func TestFabricArtifactSnapshotRoundTrip(t *testing.T) {
	want := FabricSnapshot{Minecraft: "1.21.1", Loader: "0.16.9", Installer: "1.0.1", JavaMajor: 21, ServerSize: 10, ServerSHA1: strings.Repeat("a", 40), Schema: 1}
	id, err := EncodeFabricArtifactID(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeFabricArtifactID(id)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("DecodeFabricArtifactID() = %#v, %v", got, err)
	}
	if err := validateFabricSnapshot(got, "1.21.1", "0.16.8"); err == nil {
		t.Fatal("validateFabricSnapshot() accepted a different loader")
	}
}

func TestFabricBundledResolutionAndPreparation(t *testing.T) {
	root := t.TempDir()
	major := 21
	digest := strings.Repeat("b", 64)
	installer := "installers/fabric.jar"
	resolution, err := (FabricAdapter{}).Resolve(context.Background(), nil, ResolveRequest{
		Expected:         instanceconfig.State{Exists: true, Revision: "r1"},
		MinecraftVersion: "1.21.1",
		PlatformVersion:  "0.16.9",
		JavaMinimum:      &major,
		InstallerInput: rootletinstance.InstallerInput{
			Source: "bundled", Path: &installer, SHA256: &digest,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolution.Installer == nil || resolution.Installer.Source != "bundled" || resolution.State.Revision != "r1" || resolution.JavaMajor == nil || *resolution.JavaMajor != 21 {
		t.Fatalf("bundled resolution = %#v", resolution)
	}
	runs := 0
	launch, err := (FabricAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/staged/fabric.jar",
		Run: func(_ context.Context, command string, arguments []string, directory string) error {
			runs++
			if command != "/java" || directory != root || !containsSequence(arguments, []string{"server", "-dir", root, "-mcversion", "1.21.1", "-loader", "0.16.9", "-downloadMinecraft"}) {
				t.Fatalf("installer command = %q %#v in %q", command, arguments, directory)
			}
			writeFabricOutput(t, root, "1.21.1", "0.16.9", []byte("bundled-server"))
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if runs != 1 || launch.Mode != rootletinstance.JavaModeJar || launch.Jar == nil || *launch.Jar != fabricLauncherPath {
		t.Fatalf("Prepare() = %#v, runs = %d", launch, runs)
	}
	// Incomplete setup must not accept a successful no-op over stale output.
	if _, err := (FabricAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/staged/fabric.jar",
		Run: func(context.Context, string, []string, string) error { return nil },
	}); !errors.Is(err, ErrPolicy) {
		t.Fatalf("unchanged retry error = %v", err)
	}
}

func TestFabricProviderResolutionLocksSnapshotAndRetrySkipsMetadata(t *testing.T) {
	root := t.TempDir()
	installerBytes := []byte("fabric-installer")
	installerDigest := fmt.Sprintf("%x", sha256.Sum256(installerBytes))
	serverBytes := []byte("mojang-server")
	serverDigest := fmt.Sprintf("%x", sha1.Sum(serverBytes))
	versionJSON, _ := json.Marshal(map[string]any{
		"id": "1.21.1",
		"downloads": map[string]any{"server": map[string]any{
			"url": "https://piston-data.mojang.com/server.jar", "sha1": serverDigest, "size": len(serverBytes),
		}},
		"javaVersion": map[string]any{"majorVersion": 21},
	})
	metadataDigest := fmt.Sprintf("%x", sha1.Sum(versionJSON))
	manifest, _ := json.Marshal(map[string]any{"versions": []map[string]any{{
		"id": "1.21.1", "url": "https://piston-meta.mojang.com/version.json", "sha1": metadataDigest,
	}}})
	var requests atomic.Int32
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests.Add(1)
		switch request.URL.Host + request.URL.Path {
		case "meta.fabricmc.net/v2/versions/loader/1.21.1":
			return response(http.StatusOK, "application/json", `[{"loader":{"version":"0.16.9"},"launcherMeta":{"min_java_version":17}}]`), nil
		case "meta.fabricmc.net/v2/versions/installer":
			return response(http.StatusOK, "application/json", `[{"version":"0.11.2","stable":true},{"version":"1.0.1","stable":true},{"version":"1.1.0-beta","stable":false}]`), nil
		case "maven.fabricmc.net/net/fabricmc/fabric-installer/1.0.1/fabric-installer-1.0.1.jar.sha256":
			return response(http.StatusOK, "text/plain", installerDigest+"  fabric-installer.jar\n"), nil
		case "piston-meta.mojang.com/mc/game/version_manifest_v2.json":
			return response(http.StatusOK, "application/json", string(manifest)), nil
		case "piston-meta.mojang.com/version.json":
			return response(http.StatusOK, "application/json", string(versionJSON)), nil
		case "maven.fabricmc.net/net/fabricmc/fabric-installer/1.0.1/fabric-installer-1.0.1.jar":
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
	declaredMajor := 22
	request := ResolveRequest{
		Expected:         instanceconfig.State{Exists: true, Revision: "r1"},
		MinecraftVersion: "1.21.1",
		PlatformVersion:  "0.16.9",
		JavaMinimum:      &declaredMajor,
		InstallerInput:   rootletinstance.InstallerInput{Source: "provider"},
	}
	first, err := (FabricAdapter{}).Resolve(context.Background(), acquirer, request)
	if err != nil {
		t.Fatal(err)
	}
	if first.JavaMajor == nil || *first.JavaMajor != 22 || first.Installer == nil || first.Installer.Source != "provider" {
		t.Fatalf("provider resolution = %#v", first)
	}
	snapshot, err := DecodeFabricArtifactID(first.Acquisition.Artifact.ID)
	if err != nil || snapshot.Installer != "1.0.1" || snapshot.ServerSHA1 != serverDigest || snapshot.ServerSize != int64(len(serverBytes)) {
		t.Fatalf("locked snapshot = %#v, %v", snapshot, err)
	}
	firstRequests := requests.Load()
	request.Expected = first.State
	request.Locked = &first.Acquisition.Artifact
	second, err := (FabricAdapter{}).Resolve(context.Background(), acquirer, request)
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() != firstRequests || !second.Acquisition.CacheReused || second.JavaMajor == nil || *second.JavaMajor != 22 {
		t.Fatalf("locked retry = %#v, requests %d -> %d", second, firstRequests, requests.Load())
	}
}

func TestFabricPreparationCancellationAndMetadataPolicy(t *testing.T) {
	root := t.TempDir()
	major := 21
	digest := strings.Repeat("b", 64)
	installer := "fabric.jar"
	resolution, err := (FabricAdapter{}).Resolve(context.Background(), nil, ResolveRequest{
		Expected: instanceconfig.State{Exists: true, Revision: "r1"}, MinecraftVersion: "1.21.1", PlatformVersion: "0.16.9", JavaMinimum: &major,
		InstallerInput: rootletinstance.InstallerInput{Source: "bundled", Path: &installer, SHA256: &digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = (FabricAdapter{}).Prepare(ctx, resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/installer",
		Run: func(ctx context.Context, _ string, _ []string, _ string) error { return ctx.Err() },
	})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrExternal) {
		t.Fatalf("cancelled Prepare() error = %v", err)
	}
	if _, err := parseSHA256Sidecar([]byte(strings.Repeat("A", 64))); !errors.Is(err, ErrPolicy) {
		t.Fatalf("uppercase SHA-256 error = %v", err)
	}
	client := newHTTP(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return response(http.StatusOK, "application/json", `[{"loader":{"version":"0.16.8"},"launcherMeta":{"min_java_version":21}}]`), nil
	}), map[string]struct{}{"meta.fabricmc.net": {}}, time.Second, time.Second)
	if _, err := resolveFabricLoader(context.Background(), client, "1.21.1", "0.16.9"); !errors.Is(err, ErrPolicy) {
		t.Fatalf("incompatible loader error = %v", err)
	}
}

func TestFabricPreparationRejectsServerStartSideEffects(t *testing.T) {
	root := t.TempDir()
	major := 21
	digest := strings.Repeat("b", 64)
	installer := "fabric.jar"
	resolution, err := (FabricAdapter{}).Resolve(context.Background(), nil, ResolveRequest{
		Expected: instanceconfig.State{Exists: true, Revision: "r1"}, MinecraftVersion: "1.21.1", PlatformVersion: "0.16.9", JavaMinimum: &major,
		InstallerInput: rootletinstance.InstallerInput{Source: "bundled", Path: &installer, SHA256: &digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = (FabricAdapter{}).Prepare(context.Background(), resolution, PrepareRequest{
		Root: root, JavaExecutable: "/java", InstallerPath: "/installer",
		Run: func(context.Context, string, []string, string) error {
			writeFabricOutput(t, root, "1.21.1", "0.16.9", []byte("server"))
			if err := os.WriteFile(filepath.Join(root, "eula.txt"), []byte("eula=false\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return nil
		},
	})
	if !errors.Is(err, ErrPolicy) || !strings.Contains(err.Error(), "server-runtime") {
		t.Fatalf("server-start side-effect error = %v", err)
	}
}

func TestInspectFabricLaunchRejectsEscapedOrMismatchedClosure(t *testing.T) {
	root := t.TempDir()
	writeFabricOutput(t, root, "1.21.1", "0.16.9", []byte("server"))
	snapshot := FabricSnapshot{Minecraft: "1.21.1", Loader: "0.16.9"}
	if _, err := InspectFabricLaunch(root, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "libraries", "net", "fabricmc", "fabric-loader", "0.16.9", "fabric-loader.jar")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "server.jar"), filepath.Join(root, "libraries", "net", "fabricmc", "fabric-loader", "0.16.9", "fabric-loader.jar")); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectFabricLaunch(root, snapshot); err == nil {
		t.Fatal("InspectFabricLaunch() accepted a symlinked classpath entry")
	}
	if err := os.Remove(filepath.Join(root, "libraries", "net", "fabricmc", "fabric-loader", "0.16.9", "fabric-loader.jar")); err != nil {
		t.Fatal(err)
	}
	writeZip(t, filepath.Join(root, "libraries", "net", "fabricmc", "fabric-loader", "0.16.9", "fabric-loader.jar"), map[string]string{"fabric.mod.json": `{"version":"0.16.8"}`})
	if _, err := InspectFabricLaunch(root, snapshot); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("loader mismatch error = %v", err)
	}
	t.Run("main class lookalike", func(t *testing.T) {
		root := t.TempDir()
		writeFabricOutput(t, root, "1.21.1", "0.16.9", []byte("server"))
		loader := "libraries/net/fabricmc/fabric-loader/0.16.9/fabric-loader.jar"
		intermediary := "libraries/net/fabricmc/intermediary/1.21.1/intermediary.jar"
		manifest := "Manifest-Version: 1.0\r\nMain-Class: example.FabricServerLauncherPayload\r\nClass-Path: " + loader + " " + intermediary + "\r\n\r\n"
		writeZip(t, filepath.Join(root, fabricLauncherPath), map[string]string{"META-INF/MANIFEST.MF": manifest})
		if _, err := InspectFabricLaunch(root, snapshot); err == nil || !strings.Contains(err.Error(), "no top-level") {
			t.Fatalf("lookalike main class error = %v", err)
		}
	})
	t.Run("URI class path", func(t *testing.T) {
		for _, malicious := range []string{
			"file:///tmp/evil.jar",
			"https://evil.example/evil.jar",
			"//evil.example/evil.jar",
			"libraries/evil.jar?query=1",
			"libraries/evil.jar#fragment",
			"/absolute/evil.jar",
			"%2e%2e/evil.jar",
		} {
			t.Run(strings.NewReplacer("/", "_", ":", "_").Replace(malicious), func(t *testing.T) {
				root := t.TempDir()
				writeFabricOutput(t, root, "1.21.1", "0.16.9", []byte("server"))
				loader := "libraries/net/fabricmc/fabric-loader/0.16.9/fabric-loader.jar"
				intermediary := "libraries/net/fabricmc/intermediary/1.21.1/intermediary.jar"
				manifest := "Manifest-Version: 1.0\r\nMain-Class: net.fabricmc.loader.impl.launch.server.FabricServerLauncher\r\nClass-Path: " + loader + " " + intermediary + " " + malicious + "\r\n\r\n"
				writeZip(t, filepath.Join(root, fabricLauncherPath), map[string]string{"META-INF/MANIFEST.MF": manifest})
				if _, err := InspectFabricLaunch(root, snapshot); !errors.Is(err, ErrPolicy) {
					t.Fatalf("URI class path %q error = %v", malicious, err)
				}
			})
		}
	})
	t.Run("ambiguous launchers", func(t *testing.T) {
		root := t.TempDir()
		writeFabricOutput(t, root, "1.21.1", "0.16.9", []byte("server"))
		data, err := os.ReadFile(filepath.Join(root, fabricLauncherPath))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "second-launch.jar"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := InspectFabricLaunch(root, snapshot); err == nil || !strings.Contains(err.Error(), "multiple") {
			t.Fatalf("ambiguous launcher error = %v", err)
		}
	})
	t.Run("nested name is not a candidate", func(t *testing.T) {
		root := t.TempDir()
		writeFabricOutput(t, root, "1.21.1", "0.16.9", []byte("server"))
		if err := os.Mkdir(filepath.Join(root, "nested"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(root, fabricLauncherPath), filepath.Join(root, "nested", fabricLauncherPath)); err != nil {
			t.Fatal(err)
		}
		if _, err := InspectFabricLaunch(root, snapshot); err == nil || !strings.Contains(err.Error(), "no top-level") {
			t.Fatalf("nested launcher error = %v", err)
		}
	})
	if runtime.GOOS != "windows" {
		t.Run("intermediate symlink", func(t *testing.T) {
			root := t.TempDir()
			writeFabricOutput(t, root, "1.21.1", "0.16.9", []byte("server"))
			outside := t.TempDir()
			if err := os.Rename(filepath.Join(root, "libraries"), filepath.Join(outside, "libraries")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(outside, "libraries"), filepath.Join(root, "libraries")); err != nil {
				t.Fatal(err)
			}
			if _, err := InspectFabricLaunch(root, snapshot); err == nil || !strings.Contains(err.Error(), "unsafe parent") {
				t.Fatalf("intermediate symlink error = %v", err)
			}
		})
	}
}

func TestFabricCapturedOutputFixture(t *testing.T) {
	manifest, err := os.ReadFile(filepath.Join("testdata", "fabric", "real-output", "META-INF", "MANIFEST.MF"))
	if err != nil {
		t.Fatal(err)
	}
	loaderMetadata, err := os.ReadFile(filepath.Join("testdata", "fabric", "real-output", "fabric-loader.fabric.mod.json"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeZip(t, filepath.Join(root, fabricLauncherPath), map[string]string{"META-INF/MANIFEST.MF": string(manifest)})
	entries := strings.Fields(parseManifest(manifest)["Class-Path"])
	for _, entry := range entries {
		path := filepath.Join(root, filepath.FromSlash(entry))
		if strings.Contains(entry, "/fabric-loader/0.16.9/") {
			writeZip(t, path, map[string]string{"fabric.mod.json": string(loaderMetadata)})
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("sanitized fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "server.jar"), []byte("sanitized server fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	launch, err := InspectFabricLaunch(root, FabricSnapshot{Minecraft: "1.21.1", Loader: "0.16.9"})
	if err != nil {
		t.Fatal(err)
	}
	if len(launch.ClassPath) != 8 || launch.Fingerprint == "" {
		t.Fatalf("captured fixture launch = %#v", launch)
	}
}

func writeFabricOutput(t *testing.T, root, minecraftVersion, loaderVersion string, server []byte) {
	t.Helper()
	loader := filepath.ToSlash(filepath.Join("libraries", "net", "fabricmc", "fabric-loader", loaderVersion, "fabric-loader.jar"))
	intermediary := filepath.ToSlash(filepath.Join("libraries", "net", "fabricmc", "intermediary", minecraftVersion, "intermediary.jar"))
	writeZip(t, filepath.Join(root, filepath.FromSlash(loader)), map[string]string{"fabric.mod.json": fmt.Sprintf(`{"version":%q}`, loaderVersion)})
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, filepath.FromSlash(intermediary))), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(intermediary)), []byte("intermediary"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := "Manifest-Version: 1.0\r\nMain-Class: net.fabricmc.loader.impl.launch.server.FabricServerLauncher\r\nClass-Path: " + loader + " " + intermediary + "\r\n\r\n"
	writeZip(t, filepath.Join(root, fabricLauncherPath), map[string]string{"META-INF/MANIFEST.MF": manifest})
	if err := os.WriteFile(filepath.Join(root, "server.jar"), server, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeZip(t *testing.T, path string, files map[string]string) {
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

func containsSequence(values, sequence []string) bool {
	for index := 0; index+len(sequence) <= len(values); index++ {
		if reflect.DeepEqual(values[index:index+len(sequence)], sequence) {
			return true
		}
	}
	return false
}
