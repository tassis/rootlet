package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/app"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

type readyOutput struct {
	mu     sync.Mutex
	buffer bytes.Buffer
	ready  chan string
	once   sync.Once
}

func (w *readyOutput) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buffer.Write(data)
	for _, line := range strings.Split(w.buffer.String(), "\n") {
		if strings.HasPrefix(line, "Open http://") {
			w.once.Do(func() { w.ready <- strings.TrimPrefix(line, "Open ") })
		}
	}
	return n, err
}

func TestCommandContextShutdownClosesLiveStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	output := &readyOutput{ready: make(chan string, 1)}
	command := NewRootCommand("test")
	command.SetOut(output)
	command.SetArgs([]string{"--root", t.TempDir(), "--listen", "127.0.0.1:0"})
	done := make(chan error, 1)
	go func() { done <- command.ExecuteContext(ctx) }()
	var url string
	select {
	case url = <-output.ready:
	case err := <-done:
		t.Fatalf("command ended before ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("command never became ready")
	}
	requestCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	request, _ := http.NewRequestWithContext(requestCtx, http.MethodGet, url+"/api/v1/events", nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "id:") {
		t.Fatalf("first SSE line=%q error=%v", line, err)
	}
	cancel()
	if _, err := io.ReadAll(reader); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("live stream prevented command-context shutdown")
	}
}

type failedAcceptListener struct {
	closed  bool
	failure error
}

func (l *failedAcceptListener) Accept() (net.Conn, error) { return nil, l.failure }
func (l *failedAcceptListener) Close() error              { l.closed = true; return nil }
func (*failedAcceptListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 12345}
}

func TestServeErrorClosesObservationAndSubscribers(t *testing.T) {
	application, err := app.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	sub := application.Manager.SubscribeUpdates()
	defer sub.Close()
	failure := errors.New("fixture accept failed")
	listener := &failedAcceptListener{failure: failure}
	command := NewRootCommand("test")
	command.SetOut(io.Discard)
	err = serveApplication(command, context.Background(), application, listener, "test")
	if !errors.Is(err, failure) || !listener.closed {
		t.Fatalf("serve cleanup error=%v closed=%v", err, listener.closed)
	}
	select {
	case <-sub.Done():
	default:
		t.Fatal("Serve error retained subscribers")
	}
	if err := application.Manager.FreshObservation(context.Background()); err == nil {
		t.Fatal("Serve error left observer running")
	}
}

func TestListenFailureClosesApplicationBeforeReadiness(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	application, err := app.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	sub := application.Manager.SubscribeUpdates()
	defer sub.Close()
	output := &bytes.Buffer{}
	command := NewRootCommand("test")
	command.SetOut(output)
	if err := listenApplication(command, context.Background(), application, occupied.Addr().String(), "test"); err == nil {
		t.Fatal("occupied listener unexpectedly succeeded")
	}
	if strings.Contains(output.String(), "Open http://") {
		t.Fatal("readiness printed before listener bind")
	}
	select {
	case <-sub.Done():
	default:
		t.Fatal("listen failure leaked application subscriptions")
	}
	if err := application.StartLiveUpdates(context.Background()); err == nil {
		t.Fatal("listen failure left application open")
	}
}

func TestShutdownApplicationForcesCancellationBeforeTotalBudget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes a POSIX preparation hook")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "setup.sh"), []byte("#!/bin/sh\ntouch hook-started\nsleep 300\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	application, err := app.Open(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := application.Manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"hook\"\nunix=\"setup.sh\"\nargs=[]\ntimeout_seconds=300\n[process.exec]\ncommand=\"fixture-command\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(application.Handler)
	t.Cleanup(func() { server.Close(); application.Close(context.Background()) })
	requestCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		request, _ := http.NewRequestWithContext(requestCtx, http.MethodPost, server.URL+"/api/v1/instance/prepare", nil)
		if response, err := server.Client().Do(request); err == nil {
			response.Body.Close()
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(root, "hook-started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("owned preparation hook did not start")
		}
		time.Sleep(time.Millisecond)
	}
	budget, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	started := time.Now()
	err = shutdownApplication(budget, application, server.Config)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 1500*time.Millisecond {
		t.Fatalf("forced shutdown elapsed=%s error=%v", time.Since(started), err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("forced close did not cancel HTTP action")
	}
	// The graceful phase timed out; explicit close may retry once cancellation
	// has finished. No console is closed while that active action is draining.
	cleanup, stopCleanup := context.WithTimeout(context.Background(), 3*time.Second)
	defer stopCleanup()
	if err := application.Close(cleanup); err != nil {
		t.Fatal(err)
	}
	if state := application.Manager.Runtime(); state.Status != "offline" || state.PID != 0 {
		t.Fatalf("cancelled preparation retained runtime: %+v", state)
	}
}

func cliShutdownFixture(t *testing.T, script string) (*app.Application, *httptest.Server, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("owned fixture executes POSIX shell")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "fixture.sh"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"sh\"\nargs=[\"fixture.sh\"]\n[process.stop]\nmethod=\"stdin\"\ncommand=\"quit\"\ntimeout_seconds=1\n"}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a.Handler)
	t.Cleanup(func() {
		server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := a.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	if err := a.Manager.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(root, "ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture did not become ready")
		}
		time.Sleep(time.Millisecond)
	}
	return a, server, root
}

func TestShutdownApplicationGivesGameSeparateConfiguredGrace(t *testing.T) {
	a, server, root := cliShutdownFixture(t, "touch ready; IFS= read -r line; [ \"$line\" = quit ] || exit 1; touch stopping; sleep 0.2; touch stopped; exit 0\n")
	started := time.Now()
	if err := shutdownApplicationWithin(context.Background(), a, server.Config, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "stopped")); err != nil {
		t.Fatal("HTTP budget prematurely killed the game's graceful stop")
	}
	if a.Manager.Runtime().PID != 0 || time.Since(started) < 150*time.Millisecond {
		t.Fatal("shutdown returned before actual game exit")
	}
}

func TestShutdownApplicationExpiredDeadlineStillStopsAndReapsGame(t *testing.T) {
	a, server, _ := cliShutdownFixture(t, "touch ready; sleep 300\n")
	if err := a.StartLiveUpdates(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	started := time.Now()
	err := shutdownApplication(ctx, a, server.Config)
	if !errors.Is(err, context.DeadlineExceeded) || a.Manager.Runtime().PID != 0 || time.Since(started) > time.Second {
		t.Fatalf("expired deadline cleanup=%v pid=%d elapsed=%s", err, a.Manager.Runtime().PID, time.Since(started))
	}
}

func TestShutdownContextKeepsOriginalDeadlineButIgnoresCancellation(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), time.Hour)
	deadline, _ := parent.Deadline()
	cancel()
	cleanup, stop := shutdownContext(parent)
	defer stop()
	if cleanup.Err() != nil {
		t.Fatal("caller cancellation canceled graceful cleanup")
	}
	if actual, ok := cleanup.Deadline(); !ok || !actual.Equal(deadline) {
		t.Fatal("cleanup discarded explicit caller deadline")
	}
	expired, stopExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stopExpired()
	cleanupExpired, stopCleanupExpired := shutdownContext(expired)
	defer stopCleanupExpired()
	if !errors.Is(cleanupExpired.Err(), context.DeadlineExceeded) {
		t.Fatal("expired deadline was extended")
	}
}
