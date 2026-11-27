//go:build !windows

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	rootsettings "github.com/tassis/rootlet/internal/settings"
)

// Opt-in old -> candidate -> old, with one process per owned root at a time.
// Never executes the declared game or installs Java.
func TestToolchainPersistenceCompatibility(t *testing.T) {
	baseline, candidate := os.Getenv("ROOTLET_COMPAT_BASELINE_BINARY"), os.Getenv("ROOTLET_COMPAT_CANDIDATE_BINARY")
	if baseline == "" || candidate == "" {
		t.Skip("set both ROOTLET_COMPAT_*_BINARY paths")
	}
	if baseline == candidate {
		t.Fatal("baseline and candidate must be separate binaries")
	}
	for binary, version := range map[string]string{baseline: "go1.26.10", candidate: "go1.27.4"} {
		if !strings.HasPrefix(binary, "/tmp/opencode/") {
			t.Fatal("use isolated toolchain binaries under /tmp/opencode")
		}
		info, err := buildinfo.ReadFile(binary)
		if err != nil || info.GoVersion != version {
			t.Fatalf("binary %s must use %s: %+v %v", binary, version, info, err)
		}
	}
	t.Run("valid_round_trip_and_CAS", func(t *testing.T) {
		root := t.TempDir()
		old := startCompatServer(t, baseline, root)
		old.request(t, http.MethodPost, "/api/v1/instance/bootstrap", compatBootstrap(), 200)
		var settings rootsettings.Document
		old.decode(t, "/api/v1/settings", &settings)
		old.request(t, http.MethodPut, "/api/v1/settings", map[string]any{"revision": settings.Revision, "java": map[string]string{"managedDirectory": "java-baseline"}}, 200)
		old.decode(t, "/api/v1/settings", &settings)
		configuration := old.configuration(t)
		if configuration.State != "valid" || !configuration.Exists || configuration.IdentityLocked || configuration.Definition == nil || configuration.Local == nil {
			t.Fatal("baseline did not create an unused valid instance")
		}
		before := compatFiles(t, root)
		configurationBefore := old.document(t, "/api/v1/instance/configuration")
		settingsBefore := old.document(t, "/api/v1/settings")
		assertCompatRevision(t, configuration.Revision, before["instance.json"])
		assertCompatRevision(t, settings.Revision, before["settings.json"])
		exportBefore := old.export(t)
		assertCompatFiles(t, root, before)
		old.close(t)

		current := startCompatServer(t, candidate, root)
		if !reflect.DeepEqual(current.document(t, "/api/v1/instance/configuration"), configurationBefore) || !reflect.DeepEqual(current.document(t, "/api/v1/settings"), settingsBefore) {
			t.Fatal("candidate changed public JSON values or key sets")
		}
		if actual := current.configuration(t); !reflect.DeepEqual(actual, configuration) {
			t.Fatalf("candidate changed public configuration: got %+v want %+v", actual, configuration)
		}
		var loadedSettings rootsettings.Document
		current.decode(t, "/api/v1/settings", &loadedSettings)
		if !reflect.DeepEqual(loadedSettings, settings) {
			t.Fatal("candidate changed settings projection/revision")
		}
		if actual := current.export(t); !reflect.DeepEqual(actual, exportBefore) {
			t.Fatal("candidate changed canonical export")
		}
		assertCompatFiles(t, root, before)

		update := map[string]any{"expectedExists": true, "revision": configuration.Revision, "definition": configuration.Definition, "local": configuration.Local}
		configuration.Definition["name"] = "Candidate 世界 \"<rootlet>\""
		current.request(t, http.MethodPut, "/api/v1/instance/configuration", update, 200)
		current.request(t, http.MethodPut, "/api/v1/instance/configuration", update, 409)
		settingsUpdate := map[string]any{"revision": settings.Revision, "java": map[string]string{"managedDirectory": "java-candidate"}}
		current.request(t, http.MethodPut, "/api/v1/settings", settingsUpdate, 200)
		current.request(t, http.MethodPut, "/api/v1/settings", settingsUpdate, 409)
		newConfiguration := current.configuration(t)
		current.decode(t, "/api/v1/settings", &loadedSettings)
		if newConfiguration.Revision == configuration.Revision || loadedSettings.Revision == settings.Revision {
			t.Fatal("successful candidate writes did not advance revisions")
		}
		if !reflect.DeepEqual(newConfiguration.Definition, configuration.Definition) || loadedSettings.Java.ManagedDirectory != "java-candidate" {
			t.Fatal("candidate did not persist the exact requested values")
		}
		configurationAfter := current.document(t, "/api/v1/instance/configuration")
		settingsAfter := current.document(t, "/api/v1/settings")
		after := compatFiles(t, root)
		assertCompatRevision(t, newConfiguration.Revision, after["instance.json"])
		assertCompatRevision(t, loadedSettings.Revision, after["settings.json"])
		exportAfter := current.export(t)
		assertCompatFiles(t, root, after)
		current.close(t)

		reopened := startCompatServer(t, baseline, root)
		if !reflect.DeepEqual(reopened.document(t, "/api/v1/instance/configuration"), configurationAfter) || !reflect.DeepEqual(reopened.document(t, "/api/v1/settings"), settingsAfter) {
			t.Fatal("baseline changed candidate public JSON values or key sets")
		}
		if actual := reopened.configuration(t); !reflect.DeepEqual(actual, newConfiguration) {
			t.Fatal("baseline could not read candidate configuration/revision")
		}
		var reopenedSettings rootsettings.Document
		reopened.decode(t, "/api/v1/settings", &reopenedSettings)
		if !reflect.DeepEqual(reopenedSettings, loadedSettings) {
			t.Fatal("baseline could not read candidate settings/revision")
		}
		if actual := reopened.export(t); !reflect.DeepEqual(actual, exportAfter) {
			t.Fatal("baseline changed candidate canonical export")
		}
		reopened.request(t, http.MethodPut, "/api/v1/instance/configuration", update, 409)
		reopened.request(t, http.MethodPut, "/api/v1/settings", settingsUpdate, 409)
		assertCompatFiles(t, root, after)
		reopened.close(t)
		t.Logf("old/new/old bytes and CAS preserved; configuration revisions %s -> %s", configuration.Revision, newConfiguration.Revision)
	})
	for name, original := range map[string]string{
		"malformed":   `{"formatVersion":2,"private":"compat-private-sentinel"`,
		"unsupported": `{"formatVersion":999,"private":"compat-private-sentinel"}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, ".rootlet"), 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, ".rootlet", "instance.json")
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			var expected map[string]any
			for _, binary := range []string{baseline, candidate, baseline} {
				server := startCompatServer(t, binary, root)
				configuration := server.configuration(t)
				if configuration.State != "error" || !configuration.Exists || configuration.Definition != nil {
					t.Fatal("invalid authority was accepted or replaced")
				}
				public := server.document(t, "/api/v1/instance/configuration")
				diagnostics, ok := public["diagnostics"].([]any)
				if !ok || len(diagnostics) == 0 {
					t.Fatal("invalid authority lost its diagnostics")
				}
				for _, entry := range diagnostics {
					diagnostic, ok := entry.(map[string]any)
					if !ok {
						t.Fatal("invalid diagnostic shape")
					}
					message, ok := diagnostic["message"].(string)
					if !ok || message == "" {
						t.Fatal("diagnostic message missing")
					}
					// Go permits decoder error text to change; field sets, codes,
					// paths, revision and authority state must remain identical.
					diagnostic["message"] = "<decoder diagnostic>"
				}
				if expected == nil {
					expected = public
				} else if !reflect.DeepEqual(public, expected) {
					t.Fatal("invalid configuration changed its public contract")
				}
				for _, route := range []string{"/api/v1/instance/configuration", "/api/v1/instance"} {
					body := server.request(t, http.MethodGet, route, nil, 200)
					if bytes.Contains(body, []byte("compat-private-sentinel")) {
						t.Fatal("private invalid input leaked through diagnostics")
					}
				}
				data, err := os.ReadFile(path)
				if err != nil || string(data) != original {
					t.Fatal("invalid persisted authority was rewritten")
				}
				server.close(t)
			}
		})
	}
}

type compatConfiguration struct {
	State          string         `json:"state"`
	Exists         bool           `json:"exists"`
	IdentityLocked bool           `json:"identityLocked"`
	Revision       string         `json:"revision"`
	Definition     map[string]any `json:"definition"`
	Local          map[string]any `json:"local"`
}

func compatBootstrap() map[string]string {
	return map[string]string{"source": "upload", "content": `schema_version=1
name='Baseline 世界 "<rootlet>"'
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="compat-never-executed"
args=['argument with spaces', '', '"quoted"', 'C:\server\pack', '世界']
[process.stop]
method="stdin"
command="quit"
timeout_seconds=2
`}
}

func compatFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	result := map[string][]byte{}
	for _, name := range []string{"instance.json", "settings.json"} {
		data, err := os.ReadFile(filepath.Join(root, ".rootlet", name))
		if err != nil {
			t.Fatal(err)
		}
		result[name] = data
	}
	return result
}
func assertCompatFiles(t *testing.T, root string, want map[string][]byte) {
	t.Helper()
	if !reflect.DeepEqual(compatFiles(t, root), want) {
		t.Fatal("read/rejected CAS changed persisted bytes")
	}
}
func assertCompatRevision(t *testing.T, revision string, data []byte) {
	t.Helper()
	if revision != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatal("revision does not identify original persisted bytes")
	}
}

type compatServer struct {
	base    string
	command *exec.Cmd
	done    chan struct{}
	err     error
	stderr  bytes.Buffer
	client  *http.Client
	closed  bool
}

func startCompatServer(t *testing.T, binary, root string) *compatServer {
	t.Helper()
	output := &readyOutput{ready: make(chan string, 1)}
	server := &compatServer{command: exec.Command(binary, "--root", root, "--listen", "127.0.0.1:0"), done: make(chan struct{}), client: &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}}
	server.command.Stdout = output
	server.command.Stderr = &server.stderr
	if err := server.command.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { server.err = server.command.Wait(); close(server.done) }()
	t.Cleanup(func() { server.close(t) })
	select {
	case server.base = <-output.ready:
	case <-server.done:
		t.Fatalf("compat server failed: %v %s", server.err, server.stderr.String())
	case <-time.After(5 * time.Second):
		t.Fatal("compat server not ready")
	}
	return server
}

func (s *compatServer) close(t *testing.T) {
	t.Helper()
	if s.closed {
		return
	}
	s.closed = true
	s.client.CloseIdleConnections()
	select {
	case <-s.done:
	default:
		if err := s.command.Process.Signal(os.Interrupt); err != nil {
			t.Error(err)
		}
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
			_ = s.command.Process.Kill()
			<-s.done
			t.Error("compat server shutdown exceeded bound")
		}
	}
	if s.err != nil {
		t.Errorf("compat server exit=%v %s", s.err, s.stderr.String())
	}
	if s.base != "" {
		if connection, err := net.DialTimeout("tcp", strings.TrimPrefix(s.base, "http://"), 50*time.Millisecond); err == nil {
			connection.Close()
			t.Error("compat listener remained open")
		}
	}
}

func (s *compatServer) request(t *testing.T, method, path string, body any, status int) []byte {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, s.base+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := s.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err = io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("%s %s status=%d want%d body=%s", method, path, response.StatusCode, status, data)
	}
	return data
}
func (s *compatServer) decode(t *testing.T, path string, result any) {
	t.Helper()
	if err := json.Unmarshal(s.request(t, http.MethodGet, path, nil, 200), result); err != nil {
		t.Fatal(err)
	}
}
func (s *compatServer) configuration(t *testing.T) compatConfiguration {
	t.Helper()
	var value compatConfiguration
	s.decode(t, "/api/v1/instance/configuration", &value)
	return value
}
func (s *compatServer) export(t *testing.T) map[string]any {
	t.Helper()
	return s.document(t, "/api/v1/instance/export")
}

// Preserve every public field/key. Only the dynamic schema URL origin is
// normalized, after requiring an absolute URL with a valid same-server path.
func (s *compatServer) document(t *testing.T, path string) map[string]any {
	t.Helper()
	var value map[string]any
	s.decode(t, path, &value)
	schema, ok := value["$schema"].(string)
	if !ok || schema == "" {
		t.Fatal("public response lost its schema URL")
	}
	u, err := url.Parse(schema)
	base, baseErr := url.Parse(s.base)
	if err != nil || baseErr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host != base.Host || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/schemas/") || !strings.HasSuffix(u.Path, ".json") {
		t.Fatalf("invalid public schema URL: %q", schema)
	}
	value["$schema"] = u.Path
	return value
}
