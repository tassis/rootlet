package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
	rootsettings "github.com/tassis/rootlet/internal/settings"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

func TestApplicationMutationRoutesInvalidateLiveInstance(t *testing.T) {
	root := t.TempDir()
	settings, err := rootsettings.New(root)
	if err != nil {
		t.Fatal(err)
	}
	java := &fakeJavaRuntimeService{installed: runtimejava.Descriptor{ID: runtimejava.ManagedID(21), Major: 21, Valid: true, Source: runtimejava.SourceManaged}}
	application, err := compose(root, "test", settings, java)
	if err != nil {
		t.Fatal(err)
	}
	// Actual provider/API composition, but only throwaway config files and a
	// fake Java service: no game, installer, RCON server or Java is executed.
	if _, err := application.Manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"minecraft-java\"\n[setup]\nmode=\"external\"\n[minecraft-java]\nplatform=\"vanilla\"\n[process.script]\nunix=\"run.sh\"\nwindows=\"run.cmd\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"}); err != nil {
		t.Fatal(err)
	}
	sub := application.Manager.SubscribeUpdates()
	defer sub.Close()
	assertNotice := func() {
		t.Helper()
		if notice, ok := sub.Take(); !ok || !slices.Equal(notice.Domains, []string{"instance"}) {
			t.Fatalf("expected one instance invalidation, got %+v, %v", notice, ok)
		}
	}
	providerResponse := performJSONRequest(t, application.Handler, http.MethodGet, "/api/v1/instance/provider", nil)
	var properties struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(providerResponse.Body.Bytes(), &properties); providerResponse.Code != 200 || err != nil {
		t.Fatalf("read properties status=%d error=%v", providerResponse.Code, err)
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("provider read emitted an update")
	}
	body := map[string]any{"revision": properties.Revision, "properties": map[string]string{"motd": "fixture live update", "enable-rcon": "true", "rcon.password": "fixture-only"}}
	if response := performJSONRequest(t, application.Handler, http.MethodPut, "/api/v1/instance/provider", body); response.Code != 200 {
		t.Fatalf("save properties status=%d body=%s", response.Code, response.Body)
	}
	assertNotice()
	if response := performJSONRequest(t, application.Handler, http.MethodPut, "/api/v1/instance/provider", body); response.Code != 409 {
		t.Fatal("stale provider revision was accepted")
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("provider conflict emitted an update")
	}
	if response := performJSONRequest(t, application.Handler, http.MethodPost, "/api/v1/instance/actions", map[string]any{"action": "accept-eula"}); response.Code != 200 {
		t.Fatalf("fixture provider action status=%d body=%s", response.Code, response.Body)
	}
	assertNotice()
	content, err := os.ReadFile(filepath.Join(root, "eula.txt"))
	if err != nil || !strings.Contains(string(content), "eula=true") {
		t.Fatal("provider action did not persist in the owned fixture")
	}
	if response := performJSONRequest(t, application.Handler, http.MethodPost, "/api/v1/instance/actions", map[string]any{"action": "unsupported-fixture"}); response.Code != 400 {
		t.Fatal("unknown provider action was accepted")
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("unsupported provider action emitted an update")
	}
	if response := performJSONRequest(t, application.Handler, http.MethodPost, "/api/v1/java/install", map[string]int{"major": 21}); response.Code != 200 || java.installCalls != 1 {
		t.Fatal("fixture Java install did not use the composed service")
	}
	assertNotice()
	current, err := settings.Load()
	if err != nil {
		t.Fatal(err)
	}
	if response := performJSONRequest(t, application.Handler, http.MethodPut, "/api/v1/settings", map[string]any{"revision": current.Revision, "java": map[string]string{"managedDirectory": "runtimes/java"}}); response.Code != 200 {
		t.Fatalf("settings save status=%d body=%s", response.Code, response.Body)
	}
	assertNotice()
	for _, path := range []string{"/api/v1/settings", "/api/v1/instance/provider", "/api/v1/instance/runtime", "/api/v1/instance/logs", "/api/v1/java/inventory"} {
		if response := performJSONRequest(t, application.Handler, http.MethodGet, path, nil); response.Code != 200 {
			t.Fatalf("GET %s status=%d", path, response.Code)
		}
		if _, ok := sub.Take(); ok {
			t.Fatalf("GET %s caused an invalidation loop", path)
		}
	}
}
