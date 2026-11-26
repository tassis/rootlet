package minecraft

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
)

func NewManager(root string) (*Provider, error) { return New(root, nil), nil }

func mustWrite(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

type catalogTransport func(*http.Request) (*http.Response, error)

func (f catalogTransport) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestMinecraftVersionsCachesSuccessAndReturnsStaleCatalog(t *testing.T) {
	requests := 0
	transport := catalogTransport(func(request *http.Request) (*http.Response, error) {
		requests++
		body, status := `{"latest":{"release":"1.21.4"},"versions":[{"id":"1.21.4","type":"release"},{"id":"1.20.6","type":"release"}]}`, http.StatusOK
		if requests > 1 {
			body, status = "unavailable", http.StatusBadGateway
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: request}, nil
	})
	p := New(t.TempDir(), &managed.Acquirer{HTTP: managed.NewHTTP(transport)})
	first, err := p.MinecraftVersions(context.Background())
	if err != nil || first.Stale || first.LatestRelease != "1.21.4" {
		t.Fatalf("first catalog = %#v, %v", first, err)
	}
	first.Versions[0] = "caller mutation"
	cached, err := p.MinecraftVersions(context.Background())
	if err != nil || requests != 1 || cached.Stale || cached.Versions[0] != "1.21.4" {
		t.Fatalf("cached catalog = %#v, requests=%d, err=%v", cached, requests, err)
	}
	p.versionCatalogAt = time.Now().Add(-versionCatalogTTL - time.Second)
	stale, err := p.MinecraftVersions(context.Background())
	if err != nil || requests != 2 || !stale.Stale || stale.LatestRelease != "1.21.4" {
		t.Fatalf("stale catalog = %#v, requests=%d, err=%v", stale, requests, err)
	}
	p.SetManagedAcquirer(&managed.Acquirer{HTTP: managed.NewHTTP(transport)})
	if _, err := p.MinecraftVersions(context.Background()); err == nil {
		t.Fatal("changed upstream retained stale cache")
	}
}
