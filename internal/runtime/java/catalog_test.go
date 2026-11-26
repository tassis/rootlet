package java

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(request *http.Request) (*http.Response, error) { return f(request) }

func TestAdoptiumCatalogAndLatestContract(t *testing.T) {
	requests := 0
	client := NewAdoptiumClient(doerFunc(func(request *http.Request) (*http.Response, error) {
		requests++
		if request.Header.Get("User-Agent") != "Rootlet/test" {
			t.Fatalf("User-Agent = %q", request.Header.Get("User-Agent"))
		}
		var body string
		switch request.URL.Path {
		case "/v3/info/available_releases":
			body = `{"available_releases":[23,21,8,17],"available_lts_releases":[17,8,21],"most_recent_feature_release":23,"most_recent_lts":21,"tip_version":24}`
		case "/v3/assets/latest/21/hotspot":
			query := request.URL.Query()
			if query.Get("architecture") != "x64" || query.Get("image_type") != "jre" || query.Get("os") != "linux" || query.Get("vendor") != "eclipse" {
				t.Fatalf("latest query = %v", query)
			}
			body = `[{
  "binary":{"architecture":"x64","os":"linux","package":{"checksum":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","link":"https://example.test/temurin.tar.gz","name":"OpenJDK21U-jre.tar.gz","size":123}},
  "release_name":"jdk-21.0.5+11","version":{"major":21,"semver":"21.0.5+11"}
}]`
		default:
			t.Fatalf("unexpected request path %q", request.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
	}), "Rootlet/test")
	client.GOOS = "linux"
	client.GOARCH = "amd64"

	catalog, err := client.Catalog(context.Background())
	if err != nil {
		t.Fatalf("Catalog() error = %v", err)
	}
	if got := catalog.AvailableReleases; len(got) != 4 || got[0] != 8 || got[3] != 23 || catalog.MostRecentLTS != 21 {
		t.Fatalf("Catalog() = %+v", catalog)
	}
	asset, err := client.Latest(context.Background(), 21)
	if err != nil {
		t.Fatalf("Latest() error = %v", err)
	}
	if asset.Major != 21 || asset.Version != "21.0.5+11" || asset.PackageName != "OpenJDK21U-jre.tar.gz" || asset.Size != 123 {
		t.Fatalf("Latest() = %+v", asset)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want 2", requests)
	}
}

func TestAdoptiumCatalogRejectsInvalidReleaseLists(t *testing.T) {
	for _, body := range []string{
		`{"available_releases":[17,17,21],"available_lts_releases":[17,21],"most_recent_feature_release":21,"most_recent_lts":21,"tip_version":22}`,
		`{"available_releases":[17,21],"available_lts_releases":[11,17],"most_recent_feature_release":21,"most_recent_lts":17,"tip_version":22}`,
		`{"available_releases":[0,21],"available_lts_releases":[21],"most_recent_feature_release":21,"most_recent_lts":21,"tip_version":22}`,
		`{"available_releases":[17,21],"available_lts_releases":[17,21],"most_recent_feature_release":23,"most_recent_lts":21,"tip_version":22}`,
	} {
		client := NewAdoptiumClient(doerFunc(func(request *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
		}), "Rootlet/test")
		if _, err := client.Catalog(context.Background()); err == nil {
			t.Fatalf("Catalog() accepted %s", body)
		}
	}
}

func TestAdoptiumLatestRequiresPlatformArchiveFormat(t *testing.T) {
	client := NewAdoptiumClient(doerFunc(func(request *http.Request) (*http.Response, error) {
		body := `[{"binary":{"architecture":"x64","os":"windows","package":{"checksum":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","link":"https://example.test/java.tar.gz","name":"java.tar.gz","size":10}},"release_name":"jdk-21","version":{"major":21,"semver":"21"}}]`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
	}), "Rootlet/test")
	client.GOOS = "windows"
	client.GOARCH = "amd64"
	if _, err := client.Latest(context.Background(), 21); err == nil {
		t.Fatal("Latest() accepted tar.gz for Windows")
	}
}

func TestCatalogMetadataSizeAndRedirectLimits(t *testing.T) {
	if err := decodeLimitedJSON(strings.NewReader(strings.Repeat(" ", maxMetadataBytes+1)), &struct{}{}); err == nil {
		t.Fatal("decodeLimitedJSON() accepted an oversized response")
	}
	client := secureHTTPClient()
	request, _ := http.NewRequest(http.MethodGet, "http://example.test/download", nil)
	if err := client.CheckRedirect(request, []*http.Request{{}}); err == nil {
		t.Fatal("CheckRedirect() accepted HTTPS downgrade")
	}
	secureRequest, _ := http.NewRequest(http.MethodGet, "https://example.test/download", nil)
	if err := client.CheckRedirect(secureRequest, make([]*http.Request, 10)); err == nil {
		t.Fatal("CheckRedirect() accepted too many redirects")
	}
}

func TestAdoptiumLatestRejectsInsecurePackageURL(t *testing.T) {
	client := NewAdoptiumClient(doerFunc(func(request *http.Request) (*http.Response, error) {
		body := `[{"binary":{"architecture":"x64","os":"linux","package":{"checksum":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","link":"http://example.test/java.tar.gz","name":"java.tar.gz","size":10}},"release_name":"jdk-21","version":{"major":21,"semver":"21"}}]`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
	}), "Rootlet/test")
	client.GOOS = "linux"
	client.GOARCH = "amd64"
	if _, err := client.Latest(context.Background(), 21); err == nil {
		t.Fatal("Latest() accepted an HTTP package URL")
	}
}

func TestAdoptiumLatestRejectsMismatchedPlatformMetadata(t *testing.T) {
	client := NewAdoptiumClient(doerFunc(func(request *http.Request) (*http.Response, error) {
		body := `[{"binary":{"architecture":"aarch64","os":"linux","package":{"checksum":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","link":"https://example.test/java.tar.gz","name":"java.tar.gz","size":10}},"release_name":"jdk-21","version":{"major":21,"semver":"21"}}]`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
	}), "Rootlet/test")
	client.GOOS = "linux"
	client.GOARCH = "amd64"
	if _, err := client.Latest(context.Background(), 21); err == nil {
		t.Fatal("Latest() accepted mismatched architecture metadata")
	}
}
