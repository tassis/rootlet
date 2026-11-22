package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tassis/rootlet/internal/minecraft"
)

func TestApplicationServesAPIAndFrontend(t *testing.T) {
	manager, err := minecraft.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	for _, test := range []struct {
		path        string
		contentType string
		body        string
	}{
		{path: "/api/v1/health", contentType: "application/json", body: `"status":"ok"`},
		{path: "/api/v1/overview", contentType: "application/json", body: `"name":`},
		{path: "/api/v1/runtime", contentType: "application/json", body: `"status":"offline"`},
		{path: "/api/v1/server/logs?after=0", contentType: "application/json", body: `"cursor":0`},
		{path: "/", contentType: "text/html", body: "data-sveltekit-preload-data"},
	} {
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", test.path, response.Code)
		}
		if !strings.Contains(response.Header().Get("Content-Type"), test.contentType) {
			t.Fatalf("GET %s Content-Type = %q", test.path, response.Header().Get("Content-Type"))
		}
		if !strings.Contains(response.Body.String(), test.body) {
			t.Fatalf("GET %s body = %q, want to contain %q", test.path, response.Body.String(), test.body)
		}
	}
}

func TestApplicationSplitsOverviewRuntimeAndLogs(t *testing.T) {
	manager, err := minecraft.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	for _, test := range []struct {
		path    string
		present string
		absent  string
	}{
		{path: "/api/v1/overview", present: `"root":`, absent: `"status":`},
		{path: "/api/v1/runtime", present: `"status":"offline"`, absent: `"logs":`},
		{path: "/api/v1/server/logs?after=0", present: `"lines":[]`, absent: `"status":`},
	} {
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", test.path, response.Code, response.Body.String())
		}
		if !strings.Contains(response.Body.String(), test.present) {
			t.Errorf("GET %s body = %q, want %q", test.path, response.Body.String(), test.present)
		}
		if strings.Contains(response.Body.String(), test.absent) {
			t.Errorf("GET %s body unexpectedly contains %q", test.path, test.absent)
		}
	}
}

func TestApplicationServesSPAFallbackAndRejectsMissingKitAsset(t *testing.T) {
	manager, err := minecraft.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	for _, route := range []string{"/console", "/server", "/players"} {
		request := httptest.NewRequest(http.MethodGet, route, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Type"), "text/html") {
			t.Errorf("GET %s status/content-type = %d/%q", route, response.Code, response.Header().Get("Content-Type"))
		}
	}
	indexRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	indexResponse := httptest.NewRecorder()
	handler.ServeHTTP(indexResponse, indexRequest)
	assetMatch := regexp.MustCompile(`(?:href|src)="(/_app/[^"]+\.js)"`).FindStringSubmatch(indexResponse.Body.String())
	if len(assetMatch) != 2 {
		t.Fatalf("SvelteKit module URL not found in embedded index")
	}
	assetRequest := httptest.NewRequest(http.MethodGet, assetMatch[1], nil)
	assetResponse := httptest.NewRecorder()
	handler.ServeHTTP(assetResponse, assetRequest)
	if assetResponse.Code != http.StatusOK {
		t.Fatalf("embedded SvelteKit asset %s status = %d, want 200", assetMatch[1], assetResponse.Code)
	}

	request := httptest.NewRequest(http.MethodGet, "/_app/immutable/missing.js", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing SvelteKit asset status = %d, want 404", response.Code)
	}
}

func TestServerSettingsAPIUpdatesProperties(t *testing.T) {
	root := t.TempDir()
	propertiesPath := filepath.Join(root, "server.properties")
	if err := os.WriteFile(propertiesPath, []byte("# keep\nmotd=Old\nplugin-key=plugin-value\n"), 0o600); err != nil {
		t.Fatalf("write server.properties: %v", err)
	}
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	loaded, err := manager.ServerSettings()
	if err != nil {
		t.Fatalf("ServerSettings() error = %v", err)
	}
	body := strings.NewReader(`{"properties":{"motd":"API test","difficulty":"hard"},"revision":"` + loaded.Revision + `"}`)
	request := httptest.NewRequest(http.MethodPut, "/api/v1/server/settings", body)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body = %s", response.Code, response.Body.String())
	}
	var settings minecraft.ServerSettings
	if err := json.Unmarshal(response.Body.Bytes(), &settings); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if settings.Properties["motd"] != "API test" || settings.Properties["difficulty"] != "hard" {
		t.Fatalf("updated properties = %+v", settings.Properties)
	}
	data, err := os.ReadFile(propertiesPath)
	if err != nil {
		t.Fatalf("read server.properties: %v", err)
	}
	if !strings.Contains(string(data), "# keep\n") || !strings.Contains(string(data), "plugin-key=plugin-value\n") {
		t.Fatalf("PUT did not preserve unmanaged content: %s", data)
	}
}

func TestServerSettingsAPISavesRawDocument(t *testing.T) {
	root := t.TempDir()
	propertiesPath := filepath.Join(root, "server.properties")
	if err := os.WriteFile(propertiesPath, []byte("motd=Old\n"), 0o600); err != nil {
		t.Fatalf("write server.properties: %v", err)
	}
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	raw := "# raw edit\r\nmotd=Updated directly\r\nplugin-setting = keep formatting\r\n"
	settings, err := manager.ServerSettings()
	if err != nil {
		t.Fatalf("ServerSettings() error = %v", err)
	}
	payload, err := json.Marshal(map[string]any{"raw": raw, "revision": settings.Revision})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/v1/server/settings", strings.NewReader(string(payload)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body = %s", response.Code, response.Body.String())
	}
	data, err := os.ReadFile(propertiesPath)
	if err != nil {
		t.Fatalf("read server.properties: %v", err)
	}
	if string(data) != raw {
		t.Fatalf("raw API changed the document: %q, want %q", data, raw)
	}
}

func TestOverviewDoesNotExposeRCONPassword(t *testing.T) {
	root := t.TempDir()
	properties := "enable-rcon=true\nrcon.password=do-not-expose\nrcon.port=1\n"
	if err := os.WriteFile(filepath.Join(root, "server.properties"), []byte(properties), 0o600); err != nil {
		t.Fatalf("write server.properties: %v", err)
	}
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}
	if strings.Contains(response.Body.String(), "do-not-expose") {
		t.Fatal("overview exposed the RCON password")
	}
}

func TestApplicationRejectsCrossOriginMutation(t *testing.T) {
	manager, err := minecraft.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/start", nil)
	request.Header.Set("Origin", "https://attacker.example")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", response.Code)
	}
}
