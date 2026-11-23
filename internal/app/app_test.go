package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	runtimejava "github.com/tassis/rootlet/internal/java"
	"github.com/tassis/rootlet/internal/minecraft"
	rootsettings "github.com/tassis/rootlet/internal/settings"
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
		{path: "/api/v1/instance", contentType: "application/json", body: `"configured":false`},
		{path: "/api/v1/settings", contentType: "application/json", body: `"usesDefault":true`},
		{path: "/api/v1/instance/runtime", contentType: "application/json", body: `"status":"offline"`},
		{path: "/api/v1/instance/logs?after=0", contentType: "application/json", body: `"cursor":0`},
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

func TestApplicationSettingsAPIPersistsPortableJavaDirectory(t *testing.T) {
	root := t.TempDir()
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET settings status/body = %d/%s", response.Code, response.Body.String())
	}
	var loaded struct {
		Java struct {
			ManagedDirectory          string `json:"managedDirectory"`
			EffectiveManagedDirectory string `json:"effectiveManagedDirectory"`
			UsesDefault               bool   `json:"usesDefault"`
		} `json:"java"`
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &loaded); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if !loaded.Java.UsesDefault || loaded.Java.EffectiveManagedDirectory != filepath.Join(root, ".rootlet", "java") {
		t.Fatalf("default Java settings = %+v", loaded.Java)
	}

	payload, err := json.Marshal(map[string]any{
		"java":     map[string]string{"managedDirectory": "runtimes/java"},
		"revision": loaded.Revision,
	})
	if err != nil {
		t.Fatalf("encode settings update: %v", err)
	}
	updateRequest := httptest.NewRequest(http.MethodPut, "/api/v1/settings", strings.NewReader(string(payload)))
	updateRequest.Header.Set("Content-Type", "application/json")
	updateResponse := httptest.NewRecorder()
	handler.ServeHTTP(updateResponse, updateRequest)
	if updateResponse.Code != http.StatusOK || !strings.Contains(updateResponse.Body.String(), `"managedDirectory":"runtimes/java"`) {
		t.Fatalf("PUT settings status/body = %d/%s", updateResponse.Code, updateResponse.Body.String())
	}
	data, err := os.ReadFile(filepath.Join(root, ".rootlet", "settings.json"))
	if err != nil {
		t.Fatalf("read .rootlet/settings.json: %v", err)
	}
	if !strings.Contains(string(data), `"managedDirectory": "runtimes/java"`) {
		t.Fatalf("settings.json = %s", data)
	}
	if err := os.MkdirAll(filepath.Join(root, "runtimes", "java", "temurin-21"), 0o755); err != nil {
		t.Fatalf("create custom managed slot: %v", err)
	}
	inventoryRequest := httptest.NewRequest(http.MethodGet, "/api/v1/java/inventory", nil)
	inventoryResponse := httptest.NewRecorder()
	handler.ServeHTTP(inventoryResponse, inventoryRequest)
	if inventoryResponse.Code != http.StatusOK || !strings.Contains(inventoryResponse.Body.String(), `"id":"managed:temurin-21"`) {
		t.Fatalf("GET Java inventory status/body = %d/%s", inventoryResponse.Code, inventoryResponse.Body.String())
	}
}

func TestApplicationSplitsInstanceRuntimeAndLogs(t *testing.T) {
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
		{path: "/api/v1/instance", present: `"root":`, absent: `"status":`},
		{path: "/api/v1/instance/runtime", present: `"status":"offline"`, absent: `"logs":`},
		{path: "/api/v1/instance/logs?after=0", present: `"lines":[]`, absent: `"status":`},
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

func TestInstanceAPIExposesManifestAndSavesLocalOverrides(t *testing.T) {
	root := t.TempDir()
	javaName := "java"
	if runtime.GOOS == "windows" {
		javaName = "java.exe"
	}
	java := filepath.Join(root, "runtime", "java", "bin", javaName)
	if err := os.MkdirAll(filepath.Dir(java), 0o700); err != nil {
		t.Fatalf("create Java directory: %v", err)
	}
	if err := os.WriteFile(java, []byte("fake"), 0o700); err != nil {
		t.Fatalf("write Java runtime: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "server.jar"), []byte("jar"), 0o600); err != nil {
		t.Fatalf("write server JAR: %v", err)
	}
	manifest := `schema_version = 1
[service]
name = "API Pack"
type = "minecraft-java"
[launch]
type = "jar"
java = ` + strconv.Quote(java) + `
jar = "server.jar"
initial_memory = "1G"
maximum_memory = "4G"
`
	if err := os.WriteFile(filepath.Join(root, "rootlet.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write rootlet.toml: %v", err)
	}

	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/instance", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"configured":true`) || !strings.Contains(response.Body.String(), `"id":"minecraft-java"`) {
		t.Fatalf("GET instance status/body = %d/%s", response.Code, response.Body.String())
	}

	settingsRequest := httptest.NewRequest(http.MethodGet, "/api/v1/instance/settings", nil)
	settingsResponse := httptest.NewRecorder()
	handler.ServeHTTP(settingsResponse, settingsRequest)
	if settingsResponse.Code != http.StatusOK {
		t.Fatalf("GET instance settings status/body = %d/%s", settingsResponse.Code, settingsResponse.Body.String())
	}
	var settings minecraft.InstanceSettings
	if err := json.Unmarshal(settingsResponse.Body.Bytes(), &settings); err != nil {
		t.Fatalf("decode instance settings: %v", err)
	}
	settings.Minecraft.InitialMemory = "2G"
	settings.Minecraft.MaximumMemory = "8G"
	payload, err := json.Marshal(minecraft.InstanceSettingsUpdate{
		Driver:    settings.Driver,
		Minecraft: settings.Minecraft,
		Revision:  settings.Revision,
	})
	if err != nil {
		t.Fatalf("encode instance settings: %v", err)
	}
	updateRequest := httptest.NewRequest(http.MethodPut, "/api/v1/instance/settings", strings.NewReader(string(payload)))
	updateRequest.Header.Set("Content-Type", "application/json")
	updateResponse := httptest.NewRecorder()
	handler.ServeHTTP(updateResponse, updateRequest)
	if updateResponse.Code != http.StatusOK || !strings.Contains(updateResponse.Body.String(), `"initialMemory":"2G"`) {
		t.Fatalf("PUT instance settings status/body = %d/%s", updateResponse.Code, updateResponse.Body.String())
	}
}

func TestInstanceSettingsAPICreatesDefaultMinecraftManifest(t *testing.T) {
	root := t.TempDir()
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	settingsRequest := httptest.NewRequest(http.MethodGet, "/api/v1/instance/settings", nil)
	settingsResponse := httptest.NewRecorder()
	handler.ServeHTTP(settingsResponse, settingsRequest)
	if settingsResponse.Code != http.StatusOK {
		t.Fatalf("GET instance settings status/body = %d/%s", settingsResponse.Code, settingsResponse.Body.String())
	}
	var settings minecraft.InstanceSettings
	if err := json.Unmarshal(settingsResponse.Body.Bytes(), &settings); err != nil {
		t.Fatalf("decode instance settings: %v", err)
	}
	if settings.Driver != minecraft.DriverID || settings.Minecraft == nil || settings.Minecraft.JavaRuntime != "auto" || settings.Minecraft.Java != "" || settings.Minecraft.Jar != "server.jar" || settings.Minecraft.InitialMemory != "1G" || settings.Minecraft.MaximumMemory != "2G" {
		t.Fatalf("default settings = %+v", settings)
	}
	payload, err := json.Marshal(minecraft.InstanceSettingsUpdate{
		Driver:    settings.Driver,
		Minecraft: settings.Minecraft,
		Revision:  settings.Revision,
	})
	if err != nil {
		t.Fatalf("encode instance settings: %v", err)
	}
	updateRequest := httptest.NewRequest(http.MethodPut, "/api/v1/instance/settings", strings.NewReader(string(payload)))
	updateRequest.Header.Set("Content-Type", "application/json")
	updateResponse := httptest.NewRecorder()
	handler.ServeHTTP(updateResponse, updateRequest)
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("PUT default instance settings status/body = %d/%s", updateResponse.Code, updateResponse.Body.String())
	}
	data, err := os.ReadFile(filepath.Join(root, "rootlet.toml"))
	if err != nil {
		t.Fatalf("read rootlet.toml: %v", err)
	}
	for _, expected := range []string{`type = "minecraft-java"`, `type = "jar"`, `java_runtime = "auto"`, `jar = "server.jar"`, `initial_memory = "1G"`, `maximum_memory = "2G"`, `server_args = ["nogui"]`} {
		if !strings.Contains(string(data), expected) {
			t.Fatalf("rootlet.toml missing %q:\n%s", expected, data)
		}
	}
	if strings.Contains(string(data), "java_version = 0") {
		t.Fatalf("rootlet.toml persisted an unset Java version:\n%s", data)
	}
	if strings.Contains(string(data), "\njava = ") {
		t.Fatalf("rootlet.toml persisted a raw Java executable:\n%s", data)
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

	for _, route := range []string{"/instance", "/console", "/configuration", "/server"} {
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
	request := httptest.NewRequest(http.MethodPut, "/api/v1/configuration", body)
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

func TestQuickSetupAPIsCreateConfigurationAndAcceptEULA(t *testing.T) {
	root := t.TempDir()
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	settings, err := manager.ServerSettings()
	if err != nil {
		t.Fatalf("ServerSettings() error = %v", err)
	}
	payload, err := json.Marshal(map[string]any{
		"properties": map[string]string{"motd": "Quick setup", "enable-rcon": "false"},
		"revision":   settings.Revision,
	})
	if err != nil {
		t.Fatalf("marshal configuration: %v", err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/v1/configuration", strings.NewReader(string(payload)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"exists":true`) {
		t.Fatalf("PUT configuration status/body = %d/%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "/api/v1/setup/eula", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("POST EULA status/body = %d/%s", response.Code, response.Body.String())
	}
	if !eulaFileAcceptedForTest(t, filepath.Join(root, "eula.txt")) {
		t.Fatal("POST EULA did not persist eula=true")
	}
}

func TestServerSettingsAPIRejectsEnabledRCONWithoutPassword(t *testing.T) {
	root := t.TempDir()
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	settings, err := manager.ServerSettings()
	if err != nil {
		t.Fatalf("ServerSettings() error = %v", err)
	}
	payload, err := json.Marshal(map[string]any{
		"properties": map[string]string{"enable-rcon": "true", "rcon.password": ""},
		"revision":   settings.Revision,
	})
	if err != nil {
		t.Fatalf("marshal configuration: %v", err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/v1/configuration", strings.NewReader(string(payload)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "RCON password is required") {
		t.Fatalf("PUT configuration status/body = %d/%s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "server.properties")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid RCON update created server.properties: %v", err)
	}
}

func eulaFileAcceptedForTest(t *testing.T, path string) bool {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read eula.txt: %v", err)
	}
	return strings.Contains(string(data), "eula=true")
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
	request := httptest.NewRequest(http.MethodPut, "/api/v1/configuration", strings.NewReader(string(payload)))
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

func TestInstanceDoesNotExposeRCONPassword(t *testing.T) {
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

	request := httptest.NewRequest(http.MethodGet, "/api/v1/instance", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}
	if strings.Contains(response.Body.String(), "do-not-expose") {
		t.Fatal("instance API exposed the RCON password")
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
	request := httptest.NewRequest(http.MethodPost, "/api/v1/instance/start", nil)
	request.Header.Set("Origin", "https://attacker.example")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", response.Code)
	}
}

type fakeJavaRuntimeService struct {
	inventory      runtimejava.Inventory
	catalog        runtimejava.Catalog
	installed      runtimejava.Descriptor
	inventoryErr   error
	catalogErr     error
	installErr     error
	localCalls     int
	inventoryCalls int
}

func (f *fakeJavaRuntimeService) Inventory(context.Context) (runtimejava.Inventory, error) {
	f.inventoryCalls++
	return f.inventory, f.inventoryErr
}

func (f *fakeJavaRuntimeService) LocalInventory(context.Context) (runtimejava.Inventory, error) {
	f.localCalls++
	return f.inventory, f.inventoryErr
}

func (f *fakeJavaRuntimeService) Available(context.Context) (runtimejava.Catalog, error) {
	return f.catalog, f.catalogErr
}

func (f *fakeJavaRuntimeService) Install(context.Context, int) (runtimejava.Descriptor, error) {
	return f.installed, f.installErr
}

func TestJavaRuntimeAPIResponses(t *testing.T) {
	service := &fakeJavaRuntimeService{
		inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
			ID: "managed:temurin-21", DisplayName: "Eclipse Temurin 21", Vendor: "Eclipse Adoptium", Version: "21.0.5+11", Major: 21,
			Source: runtimejava.SourceManaged, Executable: "/managed/temurin-21/bin/java", Valid: true, Architecture: "amd64",
		}}},
		catalog:   runtimejava.Catalog{AvailableReleases: []int{17, 21}, AvailableLTSReleases: []int{17, 21}, MostRecentLTS: 21},
		installed: runtimejava.Descriptor{ID: "managed:temurin-21", DisplayName: "Eclipse Temurin 21", Major: 21, Source: runtimejava.SourceManaged, Executable: "/managed/temurin-21/bin/java", Valid: true},
	}
	handler := javaTestHandler(t, service)
	for _, test := range []struct {
		method string
		path   string
		body   string
		want   string
	}{
		{method: http.MethodGet, path: "/api/v1/java/inventory", want: `"id":"managed:temurin-21"`},
		{method: http.MethodGet, path: "/api/v1/java/catalog", want: `"availableReleases":[17,21]`},
		{method: http.MethodPost, path: "/api/v1/java/install", body: `{"major":21}`, want: `"valid":true`},
	} {
		request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), test.want) {
			t.Fatalf("%s %s status/body = %d/%s", test.method, test.path, response.Code, response.Body.String())
		}
	}
}

func TestInstanceResolutionUsesSharedLocalInventoryWithoutAPIEnrichment(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "server.jar"), []byte("jar"), 0o600); err != nil {
		t.Fatalf("write server.jar: %v", err)
	}
	manifest := `schema_version = 1
[service]
type = "minecraft-java"
[launch]
type = "jar"
java_runtime = "auto"
java_version = 21
jar = "server.jar"
`
	if err := os.WriteFile(filepath.Join(root, "rootlet.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write rootlet.toml: %v", err)
	}
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	settingsStore, err := rootsettings.New(root)
	if err != nil {
		t.Fatalf("settings.New() error = %v", err)
	}
	service := &fakeJavaRuntimeService{inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{{
		ID: runtimejava.ManagedID(21), Source: runtimejava.SourceManaged, Executable: "/managed/java", Major: 21, Valid: true,
	}}}}
	handler, err := newHandler(manager, "test", settingsStore, service)
	if err != nil {
		t.Fatalf("newHandler() error = %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/instance", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"java":"/managed/java"`) {
		t.Fatalf("GET instance status/body = %d/%s", response.Code, response.Body.String())
	}
	if service.localCalls != 1 || service.inventoryCalls != 0 {
		t.Fatalf("inventory calls after readiness = local %d, enriched %d", service.localCalls, service.inventoryCalls)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/java/inventory", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || service.inventoryCalls != 1 {
		t.Fatalf("GET inventory status/calls = %d/%d", response.Code, service.inventoryCalls)
	}
}

func TestJavaRuntimeAPIErrorMappingDoesNotLeakInternals(t *testing.T) {
	secret := "https://token@example.test/private"
	for _, test := range []struct {
		name   string
		err    error
		status int
	}{
		{name: "validation", err: &runtimejava.ValidationError{Message: "Java major version must be positive"}, status: http.StatusBadRequest},
		{name: "active install", err: runtimejava.ErrInstallLocked, status: http.StatusConflict},
		{name: "slot conflict", err: runtimejava.ErrManagedSlotConflict, status: http.StatusConflict},
		{name: "provider", err: &runtimejava.ExternalError{Op: "download", Err: errors.New(secret)}, status: http.StatusBadGateway},
		{name: "integrity", err: &runtimejava.IntegrityError{Message: secret}, status: http.StatusBadGateway},
		{name: "internal", err: errors.New(secret), status: http.StatusInternalServerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := javaTestHandler(t, &fakeJavaRuntimeService{installErr: test.err})
			request := httptest.NewRequest(http.MethodPost, "/api/v1/java/install", strings.NewReader(`{"major":21}`))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status/body = %d/%s, want %d", response.Code, response.Body.String(), test.status)
			}
			if strings.Contains(response.Body.String(), secret) {
				t.Fatalf("response leaked internal error: %s", response.Body.String())
			}
		})
	}
}

func TestJavaCatalogAPIMapsProviderFailure(t *testing.T) {
	handler := javaTestHandler(t, &fakeJavaRuntimeService{catalogErr: &runtimejava.ExternalError{Op: "catalog", Err: errors.New("upstream detail")}})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/java/catalog", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadGateway || strings.Contains(response.Body.String(), "upstream detail") {
		t.Fatalf("status/body = %d/%s", response.Code, response.Body.String())
	}
}

func javaTestHandler(t *testing.T, service javaRuntimeService) http.Handler {
	t.Helper()
	root := t.TempDir()
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	settingsStore, err := rootsettings.New(root)
	if err != nil {
		t.Fatalf("settings.New() error = %v", err)
	}
	handler, err := newHandler(manager, "test", settingsStore, service)
	if err != nil {
		t.Fatalf("newHandler() error = %v", err)
	}
	return handler
}
