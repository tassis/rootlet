package managed

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

func TestMojangResolvesCurrentAndHistoricalVanillaMetadata(t *testing.T) {
	for _, test := range []struct {
		name, version, fixture string
		javaMajor              int
	}{
		{name: "current", version: "1.21.1", fixture: "current.json", javaMajor: 21},
		{name: "historical without Java metadata", version: "1.16.5", fixture: "historical.json"},
	} {
		t.Run(test.name, func(t *testing.T) {
			metadata := readMojangFixture(t, test.fixture)
			server := []byte("server!!")
			serverDigest := fmt.Sprintf("%x", sha1.Sum(server))
			metadata = []byte(strings.Replace(string(metadata), strings.Repeat("0", 40), serverDigest, 1))
			client := mojangFixtureHTTP(t, test.version, metadata, server)
			resolution, err := (Mojang{HTTP: client}).ResolveVanilla(context.Background(), test.version)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(resolution.Artifact.ID, "mojang-server:"+test.version+":size=8:java=") || resolution.Artifact.Integrity.Value != serverDigest || resolution.Size != int64(len(server)) {
				t.Fatalf("resolution = %#v", resolution)
			}
			if test.javaMajor == 0 && resolution.JavaMajor != nil {
				t.Fatalf("historical Java major = %v", *resolution.JavaMajor)
			}
			if test.javaMajor > 0 && (resolution.JavaMajor == nil || *resolution.JavaMajor != test.javaMajor) {
				t.Fatalf("Java major = %v", resolution.JavaMajor)
			}
		})
	}
}

func TestMojangRejectsMissingVersionServerAndMetadataDigestMismatch(t *testing.T) {
	metadata := readMojangFixture(t, "missing-server.json")
	client := mojangFixtureHTTP(t, "1.21.1", metadata, []byte("server!!"))
	if _, err := (Mojang{HTTP: client}).ResolveVanilla(context.Background(), "missing"); err == nil {
		t.Fatal("missing version was accepted")
	}
	if _, err := (Mojang{HTTP: client}).ResolveVanilla(context.Background(), "1.21.1"); err == nil {
		t.Fatal("missing server was accepted")
	}
	bad := mojangFixtureHTTPWithManifestDigest(t, "1.21.1", readMojangFixture(t, "current.json"), []byte("server!!"), strings.Repeat("f", 40))
	if _, err := (Mojang{HTTP: bad}).ResolveVanilla(context.Background(), "1.21.1"); err == nil {
		t.Fatal("version metadata digest mismatch was accepted")
	}
}

func TestMojangReleaseCatalogUsesDeclaredLatestAndFiltersNonReleases(t *testing.T) {
	manifest := `{"latest":{"release":"1.21.4","snapshot":"25w01a"},"versions":[{"id":"25w01a","type":"snapshot"},{"id":"1.20.6","type":"release"},{"id":"1.21.4","type":"release"},{"id":"1.20.6","type":"release"}]}`
	client := newHTTP(roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() != MojangVersionManifestURL {
			t.Fatalf("unexpected request %s", request.URL)
		}
		return response(http.StatusOK, "application/json", manifest), nil
	}), defaultAllowedHosts, time.Second, time.Second)
	catalog, err := (Mojang{HTTP: client}).ReleaseCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if catalog.LatestRelease != "1.21.4" || len(catalog.Versions) != 2 || catalog.Versions[0] != "1.21.4" || catalog.Versions[1] != "1.20.6" {
		t.Fatalf("catalog = %#v", catalog)
	}
}

func TestMojangReleaseCatalogRejectsMissingDeclaredLatest(t *testing.T) {
	client := newHTTP(roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return response(http.StatusOK, "application/json", `{"latest":{"release":"1.21.4"},"versions":[{"id":"1.20.6","type":"release"}]}`), nil
	}), defaultAllowedHosts, time.Second, time.Second)
	if _, err := (Mojang{HTTP: client}).ReleaseCatalog(context.Background()); err == nil {
		t.Fatal("catalog without its declared latest release was accepted")
	}
}

func TestVanillaPreparationLocksCachesAndReturnsGeneratedJarLaunch(t *testing.T) {
	metadata := readMojangFixture(t, "current.json")
	server := []byte("server!!")
	digest := fmt.Sprintf("%x", sha1.Sum(server))
	metadata = []byte(strings.Replace(string(metadata), strings.Repeat("0", 40), digest, 1))
	httpClient := mojangFixtureHTTP(t, "1.21.1", metadata, server)
	root := t.TempDir()
	cache, _ := NewCache(root)
	locker := &fakeLocker{}
	acquirer := &Acquirer{HTTP: httpClient, Cache: cache, Lock: locker}
	prepared, err := PrepareVanilla(context.Background(), acquirer, instanceconfig.State{Exists: true, Revision: strings.Repeat("a", 64)}, nil, "1.21.1")
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Launch.Mode != "jar" || prepared.Launch.Jar == nil || !strings.HasPrefix(*prepared.Launch.Jar, ".rootlet/cache/setup/sha1-") {
		t.Fatalf("launch = %#v", prepared.Launch)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(*prepared.Launch.Jar)))
	if err != nil || string(data) != string(server) {
		t.Fatalf("cached server = %q, %v", data, err)
	}
	retried, err := PrepareVanilla(context.Background(), acquirer, prepared.Acquisition.State, &prepared.Acquisition.Artifact, "1.21.1")
	if err != nil || retried.JavaMajor == nil || *retried.JavaMajor != 21 || !retried.Acquisition.CacheReused {
		t.Fatalf("locked retry = %#v, %v", retried, err)
	}
}

func TestVanillaPreparationRejectsServerDigestSizeAndInvalidJavaMetadata(t *testing.T) {
	server := []byte("server!!")
	for name, mutate := range map[string]func(string) string{
		"server digest":      func(source string) string { return source },
		"server size":        func(source string) string { return strings.Replace(source, `"size":8`, `"size":9`, 1) },
		"invalid Java major": func(source string) string { return strings.Replace(source, `"majorVersion":21`, `"majorVersion":0`, 1) },
	} {
		t.Run(name, func(t *testing.T) {
			metadata := mutate(string(readMojangFixture(t, "current.json")))
			if name != "server digest" {
				metadata = strings.Replace(metadata, strings.Repeat("0", 40), fmt.Sprintf("%x", sha1.Sum(server)), 1)
			}
			httpClient := mojangFixtureHTTP(t, "1.21.1", []byte(metadata), server)
			cache, _ := NewCache(t.TempDir())
			acquirer := &Acquirer{HTTP: httpClient, Cache: cache, Lock: &fakeLocker{}}
			if _, err := PrepareVanilla(context.Background(), acquirer, instanceconfig.State{Exists: true, Revision: strings.Repeat("a", 64)}, nil, "1.21.1"); err == nil {
				t.Fatalf("%s mismatch was accepted", name)
			}
		})
	}
}

func mojangFixtureHTTP(t *testing.T, version string, metadata, server []byte) *HTTP {
	t.Helper()
	digest := fmt.Sprintf("%x", sha1.Sum(metadata))
	return mojangFixtureHTTPWithManifestDigest(t, version, metadata, server, digest)
}

func mojangFixtureHTTPWithManifestDigest(t *testing.T, version string, metadata, server []byte, metadataDigest string) *HTTP {
	t.Helper()
	manifest, _ := json.Marshal(map[string]any{"versions": []map[string]any{{"id": version, "url": "https://piston-meta.mojang.com/version.json", "sha1": metadataDigest}}})
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Host + request.URL.Path {
		case "piston-meta.mojang.com/mc/game/version_manifest_v2.json":
			return response(http.StatusOK, "application/json", string(manifest)), nil
		case "piston-meta.mojang.com/version.json":
			return response(http.StatusOK, "application/json", string(metadata)), nil
		case "piston-data.mojang.com/v1/objects/server/server.jar":
			if request.Method == http.MethodHead {
				result := response(http.StatusOK, "application/java-archive", "")
				result.ContentLength = int64(len(server))
				return result, nil
			}
			return response(http.StatusOK, "application/java-archive", string(server)), nil
		default:
			t.Fatalf("unexpected Mojang request %s %s", request.Method, request.URL)
			return nil, nil
		}
	})
	return newHTTP(transport, defaultAllowedHosts, time.Second, time.Second)
}

func readMojangFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "mojang", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}
