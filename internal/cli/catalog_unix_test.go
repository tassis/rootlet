//go:build !windows

package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
)

// Compiled-binary proof that the release artifact, not the repository fallback,
// supplies the version options. No Java or game installation is performed.
func TestEmbeddedReleaseCatalog(t *testing.T) {
	binary, path := os.Getenv("ROOTLET_CATALOG_BINARY"), os.Getenv("ROOTLET_CATALOG_JSON")
	if binary == "" || path == "" {
		t.Skip("set ROOTLET_CATALOG_BINARY and ROOTLET_CATALOG_JSON")
	}
	if !strings.HasPrefix(binary, "/tmp/opencode/") {
		t.Fatal("use an isolated binary")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := managed.ParseVersionReport(data, true)
	if err != nil {
		t.Fatal(err)
	}
	seed, err := os.ReadFile("../provider/minecraft/catalog-default.json")
	if err != nil {
		t.Fatal(err)
	}
	previous, err := managed.ParseVersionReport(seed, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := catalog.CheckRetainedVersions(previous); err != nil {
		t.Fatal(err)
	}
	server := startCompatServer(t, binary, t.TempDir())
	for _, platform := range []string{"vanilla", "fabric", "neoforge", "forge"} {
		t.Run(platform, func(t *testing.T) {
			draft := map[string]any{"kind": "minecraft-java", "setup": map[string]any{"mode": "managed", "managed": map[string]any{}}, "config": map[string]any{"platform": platform, "version": "1.21.1"}}
			var desc provider.OnboardingDescription
			if err := json.Unmarshal(server.request(t, http.MethodPost, "/api/v1/onboarding/describe", draft, 200), &desc); err != nil {
				t.Fatal(err)
			}
			if desc.Catalog == nil || desc.Catalog.Revision != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatal("binary did not embed the exact generated JSON")
			}
			foundGame, foundLoader := false, platform == "vanilla"
			for _, group := range desc.Groups {
				for _, field := range group.Fields {
					if field.Key == "config.version" {
						foundGame = true
					}
					if field.Key == "config.version" && platform == "vanilla" {
						if string(field.SuggestedValue) != fmt.Sprintf("%q", catalog.LatestRelease) {
							t.Fatal("incorrect latest game")
						}
					}
					if field.Key == "config.platformVersion" {
						foundLoader = true
						want := catalog.Platforms[platform]["1.21.1"]
						if len(want) == 0 || string(field.SuggestedValue) != fmt.Sprintf("%q", want[0]) {
							t.Fatal("incorrect loader recommendation")
						}
						var actual []string
						for _, option := range field.Options {
							var v string
							if err := json.Unmarshal(option.Value, &v); err != nil {
								t.Fatal(err)
							}
							actual = append(actual, v)
						}
						if !slices.Equal(actual, append(slices.Clone(want), catalog.Previews[platform]["1.21.1"]...)) {
							t.Fatal("loader options differ from embedded catalog")
						}
					}
				}
			}
			if !foundGame || !foundLoader {
				t.Fatal("missing version fields")
			}
		})
	}
	server.close(t)
}
