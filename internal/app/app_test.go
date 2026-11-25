package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
	runtimejava "github.com/tassis/rootlet/internal/java"
	"github.com/tassis/rootlet/internal/minecraft"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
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
		{path: "/api/v1/instance/script-candidates", contentType: "application/json", body: `"candidates":[]`},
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

func TestInstanceAPIDetectsThenExplicitlyImportsRootManifest(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "instance.toml"), []byte(testExternalManifest("server")), 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/instance", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET instance = %d/%s", response.Code, response.Body.String())
	}
	var instance minecraft.InstanceSnapshot
	if err := json.Unmarshal(response.Body.Bytes(), &instance); err != nil || instance.Initialization.State != "manifest-detected" || !instance.Initialization.ManifestValid || instance.Configuration.Exists {
		t.Fatalf("detected instance = %#v, %v", instance, err)
	}
	if _, err := os.Stat(filepath.Join(root, instanceconfig.DirectoryName, instanceconfig.FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("detection wrote local authority: %v", err)
	}
	imported := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "root"})
	if imported.Code != http.StatusOK {
		t.Fatalf("root bootstrap = %d/%s", imported.Code, imported.Body.String())
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/instance?inspectManifest=true", nil))
	if err := json.Unmarshal(response.Body.Bytes(), &instance); err != nil || instance.Initialization.State != "ready" || !instance.Initialization.ManifestExists || !instance.Initialization.ManifestValid || !instance.Configuration.Exists {
		t.Fatalf("re-detected initialized instance = %#v, %v", instance, err)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/instance/configuration", nil))
	var configuration minecraft.ConfigurationSnapshot
	if err := json.Unmarshal(response.Body.Bytes(), &configuration); err != nil {
		t.Fatal(err)
	}
	if configuration.State != minecraft.ConfigurationValid || !configuration.Exists || configuration.Revision == nil || configuration.Definition.Process.Exec.Command != "server" {
		t.Fatalf("configuration = %#v", configuration)
	}
	name := "Operator Name"
	configuration.Definition.Name = &name
	configuration.Definition.Process.Exec.Args = []string{"--foreground"}
	update := minecraft.ConfigurationUpdate{ExpectedExists: true, Revision: configuration.Revision, Definition: *configuration.Definition, Local: *configuration.Local}
	updated := performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/configuration", update)
	if updated.Code != http.StatusOK || !strings.Contains(updated.Body.String(), `"Operator Name"`) || !strings.Contains(updated.Body.String(), `"--foreground"`) {
		t.Fatalf("PUT configuration = %d/%s", updated.Code, updated.Body.String())
	}
	var current minecraft.ConfigurationSnapshot
	if err := json.Unmarshal(updated.Body.Bytes(), &current); err != nil {
		t.Fatal(err)
	}
	current.Definition.Kind = "different-kind"
	forbidden := performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/configuration", minecraft.ConfigurationUpdate{
		ExpectedExists: true, Revision: current.Revision, Definition: *current.Definition, Local: *current.Local,
	})
	if forbidden.Code != http.StatusConflict {
		t.Fatalf("identity PUT = %d/%s", forbidden.Code, forbidden.Body.String())
	}
}

func TestInstanceBootstrapUploadIsUninitializedOnly(t *testing.T) {
	manager, err := minecraft.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	invalid := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "replacement", "content": testExternalManifest("invalid")})
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid bootstrap source = %d/%s", invalid.Code, invalid.Body.String())
	}
	first := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"content": testExternalManifest("uploaded")})
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"state":"valid"`) {
		t.Fatalf("bootstrap = %d/%s", first.Code, first.Body.String())
	}
	second := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"content": testExternalManifest("replacement")})
	if second.Code != http.StatusConflict {
		t.Fatalf("second bootstrap = %d/%s", second.Code, second.Body.String())
	}
	removed := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/import/preview", map[string]any{"source": "root"})
	if removed.Code != http.StatusNotFound {
		t.Fatalf("removed import route = %d/%s", removed.Code, removed.Body.String())
	}
}

func TestInstanceAPIExposesPendingVanillaDeploymentWithoutProviderURL(t *testing.T) {
	root := t.TempDir()
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	manifest := `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft]
version="1.21.1"
platform="vanilla"
[process.java]
jvm_args=[]
args=["nogui"]
`
	bootstrap := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "upload", "content": manifest, "javaRuntime": "system:existing-java"})
	if bootstrap.Code != http.StatusOK {
		t.Fatalf("bootstrap = %d/%s", bootstrap.Code, bootstrap.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "instance.toml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("guided bootstrap created instance.toml: %v", err)
	}
	configurationResponse := httptest.NewRecorder()
	handler.ServeHTTP(configurationResponse, httptest.NewRequest(http.MethodGet, "/api/v1/instance/configuration", nil))
	var configuration minecraft.ConfigurationSnapshot
	if err := json.Unmarshal(configurationResponse.Body.Bytes(), &configuration); err != nil {
		t.Fatal(err)
	}
	if configuration.Local == nil || configuration.Local.Java == nil || configuration.Local.Java.Runtime != "system:existing-java" {
		t.Fatalf("guided bootstrap Java runtime = %#v, want selected existing runtime", configuration.Local)
	}
	configuration.Definition.Process.Java.JVMArgs = []string{"-Drootlet.test=true"}
	updated := performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/configuration", publicConfigurationUpdate(configuration))
	if updated.Code != http.StatusOK {
		t.Fatalf("managed configuration round trip = %d/%s", updated.Code, updated.Body.String())
	}
	var updatedConfiguration minecraft.ConfigurationSnapshot
	if err := json.Unmarshal(updated.Body.Bytes(), &updatedConfiguration); err != nil {
		t.Fatal(err)
	}
	updatedConfiguration.Definition.Minecraft.Version = "1.21.4"
	identityChange := performJSONRequest(t, handler, http.MethodPut, "/api/v1/instance/configuration", publicConfigurationUpdate(updatedConfiguration))
	if identityChange.Code != http.StatusConflict || !strings.Contains(identityChange.Body.String(), "requires an explicit reset") {
		t.Fatalf("incomplete managed identity PUT = %d/%s", identityChange.Code, identityChange.Body.String())
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/instance", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, `"deployment":{"state":"pending","mode":"managed","platform":"vanilla","version":"1.21.1"`) {
		t.Fatalf("GET instance = %d/%s", response.Code, body)
	}
	if strings.Contains(body, "providerArtifact") || strings.Contains(body, "piston-") || strings.Contains(body, `"url":`) {
		t.Fatalf("GET instance leaked provider internals: %s", body)
	}
}

func TestInstanceAPISanitizersRemoveHostAndManagedAuthorityDetails(t *testing.T) {
	snapshot := minecraft.InstanceSnapshot{
		Root: "/private/instance", Configuration: minecraft.InstanceConfigurationStatus{Path: "/private/instance/.rootlet/instance.json"},
		Deployment: minecraft.DeploymentSummary{Mode: rootletinstance.SetupManaged, Artifact: &minecraft.DeploymentArtifactSummary{ID: "provider:https://secret.invalid/artifact", Algorithm: "sha256", Digest: "artifact-secret"}, PreparationError: "failed /private/staging/file from https://secret.invalid"},
		Launch: minecraft.LaunchSummary{
			Java: "/private/java", Target: ".rootlet/cache/setup/sha1-secret", ResolvedCommand: []string{"/private/java", "-jar", "/private/server.jar"}, Error: "failed at /private/staging/file from https://secret.invalid", Warnings: []string{"warning C:\\secret\\java.exe"},
			JVMArgs:    []string{"-Ddir=/home/alice/My Server", `-Dpath=C:\Program Files\Java`, "-Ddata=/home/使用者/秘密", "--token=supersecret"},
			ServerArgs: []string{"--url=https://secret.invalid/artifact", "--cache=.rootlet/cache/setup/secret", "nogui"},
		},
		Readiness: []minecraft.ReadinessCheck{{ID: "launch", State: "blocked", Detail: "failed /private/cache/file"}, {ID: "setup", State: "ready", Detail: "provider:https://secret.invalid/artifact is locked with artifact-secret"}},
	}
	snapshot.Configuration.Diagnostics = []rootletinstance.Diagnostic{{Path: "/private/instance/.rootlet/instance.json", Message: "bad https://secret.invalid at /private/cache"}}
	sanitized := sanitizedInstance(snapshot)
	encoded, _ := json.Marshal(sanitized)
	if strings.Contains(string(encoded), "/private") || strings.Contains(string(encoded), "sha1-secret") || strings.Contains(string(encoded), "secret.invalid") || strings.Contains(string(encoded), `C:\\secret`) || strings.Contains(string(encoded), "Program Files") || strings.Contains(string(encoded), "使用者") || strings.Contains(string(encoded), "supersecret") || strings.Contains(string(encoded), "/home/alice") {
		t.Fatalf("sanitized instance leaked host paths: %s", encoded)
	}
	if sanitized.Launch.ServerArgs[len(sanitized.Launch.ServerArgs)-1] != "nogui" {
		t.Fatalf("sanitized instance removed safe argument: %#v", sanitized.Launch.ServerArgs)
	}
	if sanitized.Deployment.Artifact != nil || sanitized.Readiness[1].Detail != "Managed setup is complete. The provider artifact is locked and verified." {
		t.Fatalf("sanitized instance exposed provider authority: %#v / %#v", sanitized.Deployment.Artifact, sanitized.Readiness[1])
	}
	pending := sanitizedInstance(minecraft.InstanceSnapshot{Readiness: []minecraft.ReadinessCheck{{ID: "launch", State: "pending", Detail: "private generated target"}}})
	if detail := pending.Readiness[0].Detail; detail != "The managed launch command will be generated during preparation." {
		t.Fatalf("pending launch detail = %q", detail)
	}
	generatedJar := ".rootlet/cache/setup/private"
	localSetup := rootletinstance.LocalSetup{
		Mode: rootletinstance.SetupManaged,
		Managed: &rootletinstance.ManagedLocalState{
			InstallerInput:  rootletinstance.InstallerInput{Source: "provider", ProviderArtifact: &rootletinstance.ProviderArtifact{ID: "vanilla", URL: "https://secret.invalid/server.jar", Integrity: rootletinstance.Integrity{Algorithm: "sha1", Value: strings.Repeat("a", 40)}}},
			GeneratedLaunch: &rootletinstance.GeneratedLaunch{Mode: "jar", Jar: &generatedJar}, Completed: true,
		},
	}
	local := rootletinstance.LocalState{Setup: localSetup}
	configuration := sanitizedConfiguration(minecraft.ConfigurationSnapshot{ConfigurationPath: "/private/config", Local: &local, Diagnostics: []rootletinstance.Diagnostic{{Path: "C:\\private\\instance.json", Message: "bad /private/cache and https://secret.invalid"}}})
	encoded, _ = json.Marshal(configuration)
	if strings.Contains(string(encoded), "secret.invalid") || strings.Contains(string(encoded), "cache/setup") || strings.Contains(string(encoded), "/private") {
		t.Fatalf("sanitized configuration leaked managed authority: %s", encoded)
	}
	if configuration.Local == nil || configuration.Local.Setup.Mode != rootletinstance.SetupManaged {
		t.Fatalf("sanitized configuration lost setup mode: %#v", configuration.Local)
	}
	if err := startAPIError(errors.New("https://secret.invalid /private/cache"), "Vanilla server preparation failed. Check the Rootlet logs and retry Start."); strings.Contains(err.Error(), "secret.invalid") || strings.Contains(err.Error(), "/private") {
		t.Fatalf("start API error leaked internals: %v", err)
	}
	if err := startAPIError(errors.New("failed"), "failed at /private/cache from https://secret.invalid"); strings.Contains(err.Error(), "secret.invalid") || strings.Contains(err.Error(), "/private") {
		t.Fatalf("preparation API error leaked internals: %v", err)
	}
	for _, err := range []error{
		instanceConfigurationAPIError(fmt.Errorf("%w: /private/cache", instanceconfig.ErrConflict), "save instance configuration"),
		instanceMutationAPIError(fmt.Errorf("%w: https://secret.invalid", instanceconfig.ErrResetRequired), "bootstrap instance"),
		instanceReadAPIError(fmt.Errorf("%w: /private/instance.json", instanceconfig.ErrNotFound), "preview instance export"),
		settingsAPIError(fmt.Errorf("%w: /private/settings.json", rootsettings.ErrConflict)),
		settingsAPIError(errors.New("https://secret.invalid/private/settings.json")),
		serverSettingsAPIError(&minecraft.ServerSettingsValidationError{Message: "invalid /private/server.properties"}, "save"),
		serverSettingsAPIError(errors.New("https://secret.invalid/private/server.properties"), "read"),
		stopAPIError(&minecraft.OperationInProgressError{Operation: "/private/stop"}),
		commandAPIError(errors.New("command failed at https://secret.invalid/private/socket")),
		javaAPIError(&runtimejava.ValidationError{Message: "invalid /private/java"}, "install Java runtime"),
	} {
		if strings.Contains(err.Error(), "secret.invalid") || strings.Contains(err.Error(), "/private") {
			t.Fatalf("instance API error leaked internals: %v", err)
		}
	}
}

func TestLifecycleAPIErrorCategoriesAreStableAndSanitized(t *testing.T) {
	secret := "https://token@example.test/private /private/cache"
	for _, test := range []struct {
		name        string
		err         error
		preparation string
		status      int
		detail      string
	}{
		{name: "operation", err: &minecraft.OperationInProgressError{Operation: secret}, status: http.StatusConflict, detail: "current state or capabilities"},
		{name: "unsupported", err: &minecraft.UnsupportedCapabilityError{Capability: secret}, status: http.StatusConflict, detail: "current state or capabilities"},
		{name: "provider network", err: &managedprovider.ExternalError{Operation: "download", Err: errors.New(secret)}, preparation: "download failed from " + secret, status: http.StatusBadGateway, detail: "[provider URL]"},
		{name: "provider policy", err: &managedprovider.PolicyError{Message: secret}, status: http.StatusBadGateway, detail: "provider resource"},
		{name: "java provider", err: &runtimejava.ExternalError{Op: "download", Err: errors.New(secret)}, status: http.StatusBadGateway, detail: "provider resource"},
		{name: "unknown", err: errors.New(secret), preparation: secret, status: http.StatusInternalServerError, detail: "Review Rootlet logs"},
	} {
		t.Run(test.name, func(t *testing.T) {
			mapped := prepareAPIError(test.err, test.preparation)
			statusErr, ok := mapped.(huma.StatusError)
			if !ok || statusErr.GetStatus() != test.status || !strings.Contains(mapped.Error(), test.detail) {
				t.Fatalf("mapped error = %T/%v, want status %d containing %q", mapped, mapped, test.status, test.detail)
			}
			if strings.Contains(mapped.Error(), "token@example.test") || strings.Contains(mapped.Error(), "/private") {
				t.Fatalf("mapped error leaked private details: %v", mapped)
			}
		})
	}
	readError := instanceReadAPIError(errors.New(secret), "preview instance export")
	if statusErr, ok := readError.(huma.StatusError); !ok || statusErr.GetStatus() != http.StatusInternalServerError {
		t.Fatalf("unknown read error = %T/%v", readError, readError)
	}
}

func TestInstanceConfigurationMalformedLocalBlocksManifestFallback(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "instance.toml"), []byte(testExternalManifest("manifest-server")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, instanceconfig.DirectoryName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, instanceconfig.DirectoryName, instanceconfig.FileName), []byte(`{broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/instance/configuration", nil))
	var configuration minecraft.ConfigurationSnapshot
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &configuration) != nil {
		t.Fatalf("GET malformed = %d/%s", response.Code, response.Body.String())
	}
	if configuration.State != minecraft.ConfigurationError || !configuration.Exists || configuration.Definition != nil || len(configuration.Diagnostics) != 1 || configuration.Diagnostics[0].Code != "invalid-local-configuration" {
		t.Fatalf("configuration = %#v", configuration)
	}
}

func TestInstanceAPIReportsDetectedManifestDiagnosticsSeparately(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "instance.toml"), []byte("schema_version=1\nkind=42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/instance", nil))
	var instance minecraft.InstanceSnapshot
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &instance) != nil {
		t.Fatalf("GET invalid manifest = %d/%s", response.Code, response.Body.String())
	}
	if instance.Configuration.Exists || instance.Initialization.State != "manifest-detected" || instance.Initialization.ManifestValid || len(instance.Initialization.ManifestDiagnostics) == 0 || instance.Initialization.ManifestDiagnostics[0].Code == "invalid-local-configuration" {
		t.Fatalf("initialization = %#v", instance.Initialization)
	}
}

func TestInstanceExportPreviewOverwriteAndRaceAPI(t *testing.T) {
	root := t.TempDir()
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"content": testExternalManifest("server")})
	if bootstrap.Code != http.StatusOK {
		t.Fatalf("bootstrap = %d/%s", bootstrap.Code, bootstrap.Body.String())
	}
	previewResponse := httptest.NewRecorder()
	handler.ServeHTTP(previewResponse, httptest.NewRequest(http.MethodGet, "/api/v1/instance/export", nil))
	var preview instanceExportPreview
	if previewResponse.Code != http.StatusOK || json.Unmarshal(previewResponse.Body.Bytes(), &preview) != nil {
		t.Fatalf("export preview = %d/%s", previewResponse.Code, previewResponse.Body.String())
	}
	if preview.LocalRevision == "" || preview.DestinationExists || strings.Contains(preview.Content, "formatVersion") || strings.Contains(preview.Content, "local") {
		t.Fatalf("preview = %#v", preview)
	}
	overwrite := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/export", map[string]any{
		"localRevision": preview.LocalRevision, "expectedDestinationExists": false, "destinationRevision": nil, "confirmOverwrite": true,
	})
	if overwrite.Code != http.StatusOK {
		t.Fatalf("overwrite = %d/%s", overwrite.Code, overwrite.Body.String())
	}
	var written instanceExportPreview
	if err := json.Unmarshal(overwrite.Body.Bytes(), &written); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "instance.toml"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	race := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/export", map[string]any{
		"localRevision": written.LocalRevision, "expectedDestinationExists": true, "destinationRevision": written.DestinationRevision, "confirmOverwrite": true,
	})
	if race.Code != http.StatusConflict {
		t.Fatalf("stale overwrite = %d/%s", race.Code, race.Body.String())
	}
}

func TestOpenAPIExposesBootstrapConfigurationExportAndNoReimport(t *testing.T) {
	manager, err := minecraft.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	body := response.Body.String()
	var document struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	for path, methods := range map[string][]string{
		"/api/v1/instance/configuration": {http.MethodGet, http.MethodPut},
		"/api/v1/instance/bootstrap":     {http.MethodPost},
		"/api/v1/instance/export":        {http.MethodGet, http.MethodPost},
		"/api/v1/instance/prepare":       {http.MethodPost},
		"/api/v1/minecraft/versions":     {http.MethodGet},
	} {
		pathItem, exists := document.Paths[path]
		if !exists {
			t.Fatalf("OpenAPI missing %s", path)
		}
		for _, method := range methods {
			if _, exists := pathItem[strings.ToLower(method)]; !exists {
				t.Fatalf("OpenAPI missing %s %s", method, path)
			}
		}
	}
	assertOpenAPIDiscriminatedUnion(t, document.Components.Schemas, "Setup", "mode", map[string][]string{
		rootletinstance.SetupManaged: {"managed"}, rootletinstance.SetupHook: {"hook"}, rootletinstance.SetupExternal: {"external"},
	})
	assertOpenAPIDiscriminatedUnion(t, document.Components.Schemas, "LocalSetup", "mode", map[string][]string{
		rootletinstance.SetupManaged: {"managed"}, rootletinstance.SetupHook: {"hook"}, rootletinstance.SetupExternal: {"external"},
	})
	localSetup := decodeOpenAPISchema(t, document.Components.Schemas, "LocalSetup")
	for _, value := range localSetup["oneOf"].([]any) {
		variant := value.(map[string]any)
		properties := variant["properties"].(map[string]any)
		for _, field := range []string{"managed", "hook", "external"} {
			if marker, exists := properties[field].(map[string]any); exists && marker["additionalProperties"] != false {
				t.Fatalf("LocalSetup %s marker exposes private fields: %#v", field, marker)
			}
		}
	}
	assertOpenAPIDiscriminatedUnion(t, document.Components.Schemas, "Process", "family", map[string][]string{
		rootletinstance.FamilyJava: {"java", "stop"}, rootletinstance.FamilyScript: {"script", "stop"}, rootletinstance.FamilyExec: {"exec", "stop"},
	})
	assertOpenAPIDiscriminatedUnion(t, document.Components.Schemas, "StopPolicy", "method", map[string][]string{
		"stdin": {"command", "timeoutSeconds"}, "terminate": {"timeoutSeconds"}, "kill": {},
	})
	stopPolicy := decodeOpenAPISchema(t, document.Components.Schemas, "StopPolicy")
	stopVariants := stopPolicy["oneOf"].([]any)
	stdinStop := findOpenAPIVariant(t, stopVariants, "method", "stdin")
	terminateStop := findOpenAPIVariant(t, stopVariants, "method", "terminate")
	killStop := findOpenAPIVariant(t, stopVariants, "method", "kill")
	assertOpenAPIRequiredExactly(t, stdinStop, "method", "command", "timeoutSeconds")
	assertOpenAPIRequiredExactly(t, terminateStop, "method", "command", "timeoutSeconds")
	assertOpenAPIRequiredExactly(t, killStop, "method", "command", "timeoutSeconds")
	if openAPISchemaAllowsNull(stdinStop["properties"].(map[string]any)["command"].(map[string]any)) || !openAPISchemaIsNull(terminateStop["properties"].(map[string]any)["command"].(map[string]any)) || !openAPISchemaIsNull(killStop["properties"].(map[string]any)["timeoutSeconds"].(map[string]any)) {
		t.Fatalf("StopPolicy nullability does not match stdin/terminate/kill contracts")
	}
	javaProcess := decodeOpenAPISchema(t, document.Components.Schemas, "JavaProcess")
	javaVariants, ok := javaProcess["oneOf"].([]any)
	if !ok || len(javaVariants) != 3 {
		t.Fatalf("JavaProcess oneOf = %#v", javaProcess["oneOf"])
	}
	managedVariant := javaVariants[0].(map[string]any)
	managedProperties := managedVariant["properties"].(map[string]any)
	for _, forbidden := range []string{"mode", "jar", "unixArgsFile", "windowsArgsFile"} {
		if _, exists := managedProperties[forbidden]; exists {
			t.Fatalf("managed Java variant contains inactive field %s", forbidden)
		}
	}
	minimumVersion := managedProperties["minimumVersion"].(map[string]any)
	if !openAPISchemaAllowsNull(minimumVersion) {
		t.Fatalf("Java minimumVersion is not nullable: %#v", minimumVersion)
	}
	jarVariant := javaVariants[1].(map[string]any)
	argfileVariant := javaVariants[2].(map[string]any)
	assertOpenAPIVariant(t, jarVariant, "mode", rootletinstance.JavaModeJar, []string{"jar", "unixArgsFile", "windowsArgsFile"})
	assertOpenAPIVariant(t, argfileVariant, "mode", rootletinstance.JavaModeArgfile, []string{"jar", "unixArgsFile", "windowsArgsFile"})
	jarProperties := jarVariant["properties"].(map[string]any)
	argfileProperties := argfileVariant["properties"].(map[string]any)
	if openAPISchemaAllowsNull(jarProperties["jar"].(map[string]any)) || !openAPISchemaIsNull(jarProperties["unixArgsFile"].(map[string]any)) || !openAPISchemaIsNull(argfileProperties["jar"].(map[string]any)) {
		t.Fatalf("JavaProcess explicit target nullability is incorrect")
	}
	if alternatives, ok := argfileVariant["anyOf"].([]any); !ok || len(alternatives) != 2 {
		t.Fatalf("argfile Java variant does not require a platform argfile: %#v", argfileVariant["anyOf"])
	}
	javaRuntime := decodeOpenAPISchema(t, document.Components.Schemas, "JavaRuntimeDescriptor")
	javaRuntimeProperties := javaRuntime["properties"].(map[string]any)
	for _, private := range []string{"executable", "error"} {
		if _, exists := javaRuntimeProperties[private]; exists {
			t.Fatalf("public Java runtime schema exposes %s", private)
		}
	}
	for _, removed := range []string{"/api/v1/instance/import", "confirmReplace", "preservation", "reimport", "re-import", "preserveExisting"} {
		if strings.Contains(body, removed) {
			t.Fatalf("OpenAPI still contains %s", removed)
		}
	}
}

func decodeOpenAPISchema(t *testing.T, schemas map[string]json.RawMessage, name string) map[string]any {
	t.Helper()
	raw, exists := schemas[name]
	if !exists {
		t.Fatalf("OpenAPI missing schema %s", name)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("decode OpenAPI schema %s: %v", name, err)
	}
	return schema
}

func assertOpenAPIDiscriminatedUnion(t *testing.T, schemas map[string]json.RawMessage, name, discriminator string, variants map[string][]string) {
	t.Helper()
	schema := decodeOpenAPISchema(t, schemas, name)
	discriminatorObject, ok := schema["discriminator"].(map[string]any)
	if !ok || discriminatorObject["propertyName"] != discriminator {
		t.Fatalf("%s discriminator = %#v", name, schema["discriminator"])
	}
	oneOf, ok := schema["oneOf"].([]any)
	if !ok || len(oneOf) != len(variants) {
		t.Fatalf("%s oneOf = %#v", name, schema["oneOf"])
	}
	found := map[string]bool{}
	for _, value := range oneOf {
		variant := value.(map[string]any)
		properties := variant["properties"].(map[string]any)
		discriminatorSchema := properties[discriminator].(map[string]any)
		tag, _ := discriminatorSchema["const"].(string)
		requiredFields, exists := variants[tag]
		if !exists {
			t.Fatalf("%s has unexpected %s const %q", name, discriminator, tag)
		}
		assertOpenAPIVariant(t, variant, discriminator, tag, requiredFields)
		if variant["additionalProperties"] != false {
			t.Fatalf("%s %s variant permits inactive fields", name, tag)
		}
		found[tag] = true
	}
	if len(found) != len(variants) {
		t.Fatalf("%s variants = %#v, want %#v", name, found, variants)
	}
}

func findOpenAPIVariant(t *testing.T, variants []any, discriminator, tag string) map[string]any {
	t.Helper()
	for _, value := range variants {
		variant := value.(map[string]any)
		properties := variant["properties"].(map[string]any)
		if properties[discriminator].(map[string]any)["const"] == tag {
			return variant
		}
	}
	t.Fatalf("OpenAPI union missing %s=%s", discriminator, tag)
	return nil
}

func assertOpenAPIRequiredExactly(t *testing.T, variant map[string]any, fields ...string) {
	t.Helper()
	required := variant["required"].([]any)
	if len(required) != len(fields) {
		t.Fatalf("required fields = %#v, want %#v", required, fields)
	}
	set := map[string]bool{}
	for _, value := range required {
		set[value.(string)] = true
	}
	for _, field := range fields {
		if !set[field] {
			t.Fatalf("required fields = %#v, missing %s", required, field)
		}
	}
}

func assertOpenAPIVariant(t *testing.T, variant map[string]any, discriminator, tag string, requiredFields []string) {
	t.Helper()
	properties := variant["properties"].(map[string]any)
	discriminatorSchema := properties[discriminator].(map[string]any)
	if discriminatorSchema["const"] != tag {
		t.Fatalf("%s variant discriminator = %#v", tag, discriminatorSchema)
	}
	required := map[string]bool{}
	for _, value := range variant["required"].([]any) {
		required[value.(string)] = true
	}
	for _, field := range append([]string{discriminator}, requiredFields...) {
		if !required[field] {
			t.Fatalf("%s variant does not require %s: %#v", tag, field, variant["required"])
		}
	}
}

func openAPISchemaAllowsNull(schema map[string]any) bool {
	if types, ok := schema["type"].([]any); ok {
		for _, value := range types {
			if value == "null" {
				return true
			}
		}
	}
	for _, keyword := range []string{"anyOf", "oneOf"} {
		if alternatives, ok := schema[keyword].([]any); ok {
			for _, alternative := range alternatives {
				if candidate, ok := alternative.(map[string]any); ok && candidate["type"] == "null" {
					return true
				}
			}
		}
	}
	return false
}

func openAPISchemaIsNull(schema map[string]any) bool {
	return schema["type"] == "null"
}

func TestMinecraftVersionsAPIUsesMojangCatalogAndSanitizesFailure(t *testing.T) {
	manager, err := minecraft.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager.SetManagedAcquirer(&managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(appRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		body := `{"latest":{"release":"1.21.4"},"versions":[{"id":"1.21.4","type":"release"},{"id":"25w01a","type":"snapshot"}]}`
		return appResponse(http.StatusOK, "application/json", body), nil
	}))})
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/minecraft/versions", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"latestRelease":"1.21.4"`) || !strings.Contains(response.Body.String(), `"versions":["1.21.4"]`) || strings.Contains(response.Body.String(), "25w01a") {
		t.Fatalf("catalog response = %d/%s", response.Code, response.Body.String())
	}

	manager.SetManagedAcquirer(&managedprovider.Acquirer{HTTP: managedprovider.NewHTTP(appRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return appResponse(http.StatusBadGateway, "text/plain", "secret upstream body"), nil
	}))})
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/minecraft/versions", nil))
	if response.Code != http.StatusBadGateway || strings.Contains(response.Body.String(), "secret") {
		t.Fatalf("catalog failure = %d/%s", response.Code, response.Body.String())
	}
}

func TestPrepareAPILeavesRuntimeOfflineAndDoesNotStartProcess(t *testing.T) {
	root := t.TempDir()
	manager, err := minecraft.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, "test")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/bootstrap", map[string]any{"source": "upload", "content": testExternalManifest("definitely-do-not-run")})
	if bootstrap.Code != http.StatusOK {
		t.Fatalf("bootstrap = %d/%s", bootstrap.Code, bootstrap.Body.String())
	}
	prepared := performJSONRequest(t, handler, http.MethodPost, "/api/v1/instance/prepare", nil)
	if prepared.Code != http.StatusOK || !strings.Contains(prepared.Body.String(), "instance prepared") {
		t.Fatalf("prepare = %d/%s", prepared.Code, prepared.Body.String())
	}
	runtime := manager.Runtime()
	if runtime.Status != "offline" || runtime.PID != 0 {
		t.Fatalf("runtime after prepare = %#v", runtime)
	}
	if runtime.Preparation == nil || runtime.Preparation.State != "succeeded" || runtime.Preparation.Percent != 100 {
		t.Fatalf("runtime preparation after prepare = %#v", runtime.Preparation)
	}
	runtimeResponse := performJSONRequest(t, handler, http.MethodGet, "/api/v1/instance/runtime", nil)
	if runtimeResponse.Code != http.StatusOK || !strings.Contains(runtimeResponse.Body.String(), `"preparation":{"attempt":1,"state":"succeeded"`) || !strings.Contains(runtimeResponse.Body.String(), `"percent":100`) {
		t.Fatalf("runtime progress response = %d/%s", runtimeResponse.Code, runtimeResponse.Body.String())
	}
}

func testExternalManifest(command string) string {
	return `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="` + command + `"
args=[]
[process.stop]
method="kill"
`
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
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "Server settings request is invalid.") {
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
		inventory: runtimejava.Inventory{Runtimes: []runtimejava.Descriptor{
			{
				ID: "managed:temurin-21", DisplayName: "Eclipse Temurin 21", Vendor: "Eclipse Adoptium", Version: "21.0.5+11", Major: 21,
				Source: runtimejava.SourceManaged, Executable: "/managed/temurin-21/bin/java", Valid: true, Architecture: "amd64",
			},
			{
				ID: "system:broken", DisplayName: "Broken Java", Source: runtimejava.SourceSystem,
				Executable: "C:\\private\\java.exe", Error: "probe failed for C:\\private\\java.exe", Valid: false,
			},
		}},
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
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, test.want) {
			t.Fatalf("%s %s status/body = %d/%s", test.method, test.path, response.Code, response.Body.String())
		}
		if strings.Contains(body, `"executable"`) || strings.Contains(body, `"error"`) || strings.Contains(body, "/managed/temurin-21") || strings.Contains(body, `C:\\private`) {
			t.Fatalf("%s %s leaked Java runtime internals: %s", test.method, test.path, body)
		}
		if test.path == "/api/v1/java/inventory" && !strings.Contains(body, `"unavailableReason":"probe-failed"`) {
			t.Fatalf("inventory omitted stable unavailable reason: %s", body)
		}
	}
}

func TestInstanceResolutionUsesSharedLocalInventoryWithoutAPIEnrichment(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "server.jar"), []byte("jar"), 0o600); err != nil {
		t.Fatalf("write server.jar: %v", err)
	}
	writeLocalJavaInstance(t, root, "auto", 21)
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
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"javaRuntime":"managed:temurin-21"`) || !strings.Contains(response.Body.String(), `"javaRuntimeSelection":"auto"`) || strings.Contains(response.Body.String(), "/managed/java") {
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

func writeLocalJavaInstance(t *testing.T, root, runtimeID string, minimumVersion int) {
	t.Helper()
	kind := minecraft.DriverID
	jar := "server.jar"
	stop := "stop"
	timeout := 30
	initial := "1G"
	maximum := "4G"
	java := &rootletinstance.JavaProcess{
		Mode: "jar", InitialHeap: &initial, MaximumHeap: &maximum, JVMArgs: []string{}, Jar: &jar, Args: []string{},
	}
	if minimumVersion > 0 {
		java.MinimumVersion = &minimumVersion
	}
	definition := rootletinstance.Definition{
		Kind:  kind,
		Setup: rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}},
		Process: rootletinstance.Process{
			Family: rootletinstance.FamilyJava, Java: java,
			Stop: rootletinstance.StopPolicy{Method: "stdin", Command: &stop, TimeoutSeconds: &timeout},
		},
	}
	store, err := instanceconfig.New(root)
	if err != nil {
		t.Fatalf("instanceconfig.New() error = %v", err)
	}
	if _, err := store.Save(instanceconfig.Document{
		FormatVersion: instanceconfig.FormatVersion,
		Definition:    definition,
		Local: rootletinstance.LocalState{
			Java:  &rootletinstance.JavaLocalState{Runtime: runtimeID},
			Setup: rootletinstance.LocalSetup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalLocalState{}},
		},
	}, instanceconfig.State{}); err != nil {
		t.Fatalf("save local Java instance: %v", err)
	}
}

func performJSONRequest(t *testing.T, handler http.Handler, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal %s %s body: %v", method, target, err)
	}
	request := httptest.NewRequest(method, target, strings.NewReader(string(payload)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func publicConfigurationUpdate(configuration minecraft.ConfigurationSnapshot) map[string]any {
	setup := map[string]any{"mode": configuration.Local.Setup.Mode}
	switch configuration.Local.Setup.Mode {
	case rootletinstance.SetupManaged:
		setup["managed"] = map[string]any{}
	case rootletinstance.SetupHook:
		setup["hook"] = map[string]any{}
	case rootletinstance.SetupExternal:
		setup["external"] = map[string]any{}
	}
	return map[string]any{
		"expectedExists": true,
		"revision":       configuration.Revision,
		"definition":     configuration.Definition,
		"local": map[string]any{
			"java":  configuration.Local.Java,
			"setup": setup,
		},
	}
}

type appRoundTripFunc func(*http.Request) (*http.Response, error)

func (roundTrip appRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

func appResponse(status int, contentType, body string) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": []string{contentType}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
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
