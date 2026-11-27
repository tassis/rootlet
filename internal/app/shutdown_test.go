package app

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/store/serverstate"
)

func TestApplicationCloseSealsAdmissionAndWaitsForActiveHandlers(t *testing.T) {
	application, err := Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	var closed atomic.Int32
	application.closeConsole = func() error { closed.Add(1); return nil }
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	defer finish()
	application.Handler = application.requests.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release; w.WriteHeader(200) }))
	go func() {
		defer close(done)
		application.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/fixture-action", nil))
	}()
	<-entered
	sub := application.Manager.SubscribeUpdates()
	defer sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := application.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("active handler close=%v", err)
	}
	if closed.Load() != 0 {
		t.Fatal("shared Console closed while an admitted action remained active")
	}
	select {
	case <-sub.Done():
	default:
		t.Fatal("stream registry was not closed before HTTP drain")
	}
	rejected := httptest.NewRecorder()
	application.Handler.ServeHTTP(rejected, httptest.NewRequest(http.MethodGet, "/fixture-new", nil))
	if rejected.Code != 503 {
		t.Fatal("shutdown admitted new work after its zero-handler check")
	}
	finish()
	<-done
	if err := application.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := application.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if closed.Load() != 1 {
		t.Fatalf("Console close calls=%d", closed.Load())
	}
	if err := application.StartLiveUpdates(context.Background()); err == nil {
		t.Fatal("closed application restarted observation")
	}
}

func appShutdownFixture(t *testing.T, hook ...string) (*Application, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("owned fixture executes POSIX shell")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "fixture.sh"), []byte("touch ready; while IFS= read -r line; do if [ \"$line\" = quit ]; then touch stopping; while [ ! -f release ]; do sleep 0.01; done; touch stopped; exit 0; fi; done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := Open(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	setup := "[setup]\nmode=\"external\"\n"
	if len(hook) > 0 {
		if err := os.WriteFile(filepath.Join(root, "setup.sh"), []byte(hook[0]), 0o700); err != nil {
			t.Fatal(err)
		}
		setup = "[setup]\nmode=\"hook\"\nunix=\"setup.sh\"\nargs=[]\ntimeout_seconds=10\n"
	}
	if _, err := a.Manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n" + setup + "[process.exec]\ncommand=\"sh\"\nargs=[\"fixture.sh\"]\n[process.stop]\nmethod=\"stdin\"\ncommand=\"quit\"\ntimeout_seconds=3\n"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(root, "setup-release"), nil, 0o600)
		_ = os.WriteFile(filepath.Join(root, "release"), nil, 0o600)
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := a.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return a, root
}

func appWaitFile(t *testing.T, root, name string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("fixture did not create %s", name)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestApplicationCloseWaitsForGameBeforeConsoleAndSerializesClosers(t *testing.T) {
	a, root := appShutdownFixture(t)
	if err := a.Manager.Start(); err != nil {
		t.Fatal(err)
	}
	appWaitFile(t, root, "ready")
	var closed atomic.Int32
	a.closeConsole = func() error {
		if a.Manager.Runtime().PID != 0 {
			t.Error("Console closed before game reap")
		}
		closed.Add(1)
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- a.Close(context.Background()) }()
	appWaitFile(t, root, "stopping")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := a.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("concurrent Close=%v", err)
	}
	if closed.Load() != 0 {
		t.Fatal("concurrent Close interrupted graceful game shutdown")
	}
	if err := os.WriteFile(filepath.Join(root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	appWaitFile(t, root, "stopped")
	if err := a.Close(context.Background()); err != nil || closed.Load() != 1 {
		t.Fatalf("idempotent Close=%v console calls=%d", err, closed.Load())
	}
}

func TestApplicationCloseDrainsLateStartThenStopsItsNewProcess(t *testing.T) {
	a, root := appShutdownFixture(t, "#!/bin/sh\ntouch setup-started; while [ ! -f setup-release ]; do sleep 0.01; done\n")
	actionDone := make(chan int, 1)
	go func() {
		response := httptest.NewRecorder()
		a.Handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/instance/start", nil))
		actionDone <- response.Code
	}()
	appWaitFile(t, root, "setup-started")
	var closed atomic.Int32
	a.closeConsole = func() error {
		if a.Manager.Runtime().PID != 0 {
			t.Error("late Start game still owned at Console close")
		}
		closed.Add(1)
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- a.Close(context.Background()) }()
	deadline := time.Now().Add(time.Second)
	for {
		a.requests.mu.Lock()
		sealed := a.requests.sealed
		a.requests.mu.Unlock()
		if sealed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("admission not sealed")
		}
		time.Sleep(time.Millisecond)
	}
	if a.Manager.Runtime().PID != 0 || closed.Load() != 0 {
		t.Fatal("fixture did not hold Start before process creation")
	}
	if err := os.WriteFile(filepath.Join(root, "setup-release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := <-actionDone; code != 200 {
		t.Fatalf("late Start response=%d", code)
	}
	appWaitFile(t, root, "stopping")
	if closed.Load() != 0 {
		t.Fatal("resources closed while late-started game was stopping")
	}
	if err := os.WriteFile(filepath.Join(root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a.Manager.Runtime().PID != 0 || closed.Load() != 1 {
		t.Fatal("late-started game was not reaped before resources")
	}
}

func TestApplicationLiveUpdatesStopReleasesActualSSEBeforeHTTPShutdown(t *testing.T) {
	application, err := Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := application.StartLiveUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	if err := application.StartLiveUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(application.Handler)
	t.Cleanup(func() {
		application.StopLiveUpdates(context.Background())
		server.Close()
		application.Close(context.Background())
	})
	requestCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	request, _ := http.NewRequestWithContext(requestCtx, http.MethodGet, server.URL+"/api/v1/events", nil)
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data:") {
			break
		}
	}
	application.requests.mu.Lock()
	active := application.requests.active
	application.requests.mu.Unlock()
	if active != 1 {
		t.Fatalf("stream not owned by application drain: active=%d", active)
	}
	if err := application.StopLiveUpdates(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(reader); err != nil {
		t.Fatal(err)
	}
	shutdown, stopShutdown := context.WithTimeout(context.Background(), time.Second)
	defer stopShutdown()
	if err := server.Config.Shutdown(shutdown); err != nil {
		t.Fatal(err)
	}
	if err := application.Close(shutdown); err != nil {
		t.Fatal(err)
	}
}

func TestApplicationCloseStopsOwnedGameProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes POSIX cat")
	}
	application, err := Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := application.Manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"cat\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if application.Manager.Runtime().PID != 0 {
			_ = application.Manager.Stop(context.Background())
		}
		deadline := time.Now().Add(3 * time.Second)
		for application.Manager.Runtime().PID != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if application.Manager.Runtime().PID != 0 {
			t.Error("owned fixture process did not stop")
		}
		_ = application.Close(context.Background())
	})
	if err := application.StartLiveUpdates(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := application.Manager.Start(); err != nil {
		t.Fatal(err)
	}
	pid := application.Manager.Runtime().PID
	if pid == 0 {
		t.Fatal("fixture process was not owned")
	}
	if err := application.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if application.Manager.Runtime().PID != 0 {
		t.Fatal("application Close did not wait for the owned game to stop")
	}
}
