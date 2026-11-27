//go:build !windows

package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/store/serverstate"
)

type signalOutput struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (o *signalOutput) Write(data []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buffer.Write(data)
}
func (o *signalOutput) String() string { o.mu.Lock(); defer o.mu.Unlock(); return o.buffer.String() }

// Opt-in actual compiled Rootlet process, not the Go test helper process.
func TestBinarySignalsStopOwnedGameBeforeRootletExit(t *testing.T) {
	binary := os.Getenv("ROOTLET_SHUTDOWN_BINARY")
	if binary == "" {
		t.Skip("set ROOTLET_SHUTDOWN_BINARY to an isolated latest binary")
	}
	if !strings.HasPrefix(binary, "/tmp/opencode/") {
		t.Fatal("use an isolated test binary under /tmp/opencode")
	}
	for _, scenario := range []struct {
		name   string
		signal syscall.Signal
		ignore bool
	}{
		{"SIGINT", syscall.SIGINT, false}, {"SIGTERM", syscall.SIGTERM, false}, {"SIGTERM_force", syscall.SIGTERM, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			script := "touch ready; while IFS= read -r line; do if [ \"$line\" = quit ]; then touch stopping; sleep 0.1; touch stopped; exit 0; fi; done\n"
			if scenario.ignore {
				script = "touch ready; trap '' TERM; sleep 300\n"
			}
			if err := os.WriteFile(filepath.Join(root, "fixture.sh"), []byte(script), 0o600); err != nil {
				t.Fatal(err)
			}
			command := exec.Command(binary, "--root", root, "--listen", "127.0.0.1:0")
			var stderr signalOutput
			command.Stderr = &stderr
			output, err := command.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			var waitErr error
			go func() { waitErr = command.Wait(); close(done) }()
			ready := make(chan string, 1)
			go func() {
				scanner := bufio.NewScanner(output)
				for scanner.Scan() {
					if line := scanner.Text(); strings.HasPrefix(line, "Open http://") {
						ready <- strings.TrimPrefix(line, "Open ")
					}
				}
			}()
			gamePID := 0
			defer func() {
				select {
				case <-done:
				default:
					_ = command.Process.Signal(os.Interrupt)
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						_ = command.Process.Kill()
						<-done
					}
				}
				if gamePID != 0 && syscall.Kill(gamePID, 0) == nil {
					_ = syscall.Kill(-gamePID, syscall.SIGKILL)
				}
			}()
			var base string
			select {
			case base = <-ready:
			case <-done:
				t.Fatalf("Rootlet exited before readiness: %v %s", waitErr, stderr.String())
			case <-time.After(5 * time.Second):
				t.Fatal("Rootlet not ready")
			}
			transport := &http.Transport{Proxy: nil}
			client := &http.Client{Transport: transport}
			defer transport.CloseIdleConnections()
			request := func(method, path string, body any) []byte {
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
				req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				if body != nil {
					req.Header.Set("Content-Type", "application/json")
				}
				response, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				data, readErr := io.ReadAll(response.Body)
				closeErr := response.Body.Close()
				if readErr != nil || closeErr != nil {
					t.Fatalf("response completion=%v %v", readErr, closeErr)
				}
				if response.StatusCode != 200 {
					t.Fatalf("%s %s status=%d", method, path, response.StatusCode)
				}
				return data
			}
			request(http.MethodPost, "/api/v1/instance/bootstrap", serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"sh\"\nargs=[\"fixture.sh\"]\n[process.stop]\nmethod=\"stdin\"\ncommand=\"quit\"\ntimeout_seconds=1\n"})
			request(http.MethodPost, "/api/v1/instance/start", nil)
			var runtime struct {
				PID int `json:"pid"`
			}
			if err := json.Unmarshal(request(http.MethodGet, "/api/v1/instance/runtime", nil), &runtime); err != nil {
				t.Fatal(err)
			}
			gamePID = runtime.PID
			if gamePID == 0 {
				t.Fatal("game process not owned")
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				if _, err := os.Stat(filepath.Join(root, "ready")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("game fixture not ready")
				}
				time.Sleep(time.Millisecond)
			}
			if err := command.Process.Signal(scenario.signal); err != nil {
				t.Fatal(err)
			}
			stopStarted := time.Now()
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				_, stoppingErr := os.Stat(filepath.Join(root, "stopping"))
				_, stoppedErr := os.Stat(filepath.Join(root, "stopped"))
				connection, dialErr := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), 50*time.Millisecond)
				if dialErr == nil {
					connection.Close()
				}
				t.Fatalf("Rootlet did not finish bounded shutdown: elapsed=%s stopping=%v stopped=%v gameAlive=%v listenerAlive=%v stderr=%s", time.Since(stopStarted), stoppingErr == nil, stoppedErr == nil, syscall.Kill(gamePID, 0) == nil, dialErr == nil, stderr.String())
			}
			if scenario.ignore {
				if waitErr == nil || !strings.Contains(stderr.String(), "forced shutdown") {
					t.Fatalf("forced shutdown not reported: %v %s", waitErr, stderr.String())
				}
			} else {
				if waitErr != nil {
					t.Fatalf("graceful Rootlet exit=%v %s", waitErr, stderr.String())
				}
				if _, err := os.Stat(filepath.Join(root, "stopped")); err != nil {
					t.Fatal("Rootlet exited before game graceful stop marker")
				}
			}
			if err := syscall.Kill(gamePID, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("owned game PID%d survived Rootlet exit: %v", gamePID, err)
			}
			if connection, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), 50*time.Millisecond); err == nil {
				connection.Close()
				t.Fatal("owned Rootlet listener survived process exit")
			}
			t.Logf("owned Rootlet/game exited; signal=%s forced=%v listener=%s gamePID=%d", scenario.signal, scenario.ignore, base, gamePID)
		})
	}
}
