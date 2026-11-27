package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

type recordedUpdateSource struct {
	mu      sync.Mutex
	manager *lifecycle.Manager
	subs    chan *lifecycle.UpdateSubscription
	gate    <-chan struct{}
}

func (s *recordedUpdateSource) ServerEpoch() string { return s.manager.ServerEpoch() }
func (s *recordedUpdateSource) SubscribeUpdates() *lifecycle.UpdateSubscription {
	sub := s.manager.SubscribeUpdates()
	s.subs <- sub
	s.mu.Lock()
	gate := s.gate
	s.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return sub
}

func eventFixture(t *testing.T, coalesce, heartbeat time.Duration) (*lifecycle.Manager, *recordedUpdateSource, http.Handler) {
	t.Helper()
	manager, dependencies, _ := mutationFixture(t, provider.Services{})
	source := &recordedUpdateSource{manager: manager, subs: make(chan *lifecycle.UpdateSubscription, 16)}
	router := chi.NewRouter()
	router.Use(liveResponses(source))
	api := humachi.New(router, huma.DefaultConfig("live fixture", "test"))
	registerOnboarding(api, dependencies)
	registerInstanceRoutes(api, manager, dependencies)
	registerLifecycleRoutes(api, manager)
	(&eventHandler{source: source, coalesce: coalesce, heartbeat: heartbeat}).register(api)
	configureLifecycleOpenAPI(api.OpenAPI())
	t.Cleanup(manager.CloseUpdates)
	return manager, source, router
}

type eventFrame struct {
	Name, ID, Retry string
	HasID           bool
	Data            json.RawMessage
}

func readEvent(reader *bufio.Reader) (eventFrame, error) {
	frame := eventFrame{}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return frame, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if frame.Name != "" || frame.Data != nil {
				return frame, nil
			}
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch key {
		case "event":
			frame.Name = value
		case "id":
			frame.HasID = true
			frame.ID = value
		case "retry":
			frame.Retry = value
		case "data":
			frame.Data = append(frame.Data, value...)
		}
	}
}

func openEventStream(t *testing.T, client *http.Client, url, lastID string, timeout time.Duration) (*http.Response, *bufio.Reader) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Last-Event-ID", lastID)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { response.Body.Close() })
	if response.StatusCode != 200 {
		t.Fatalf("stream status=%d", response.StatusCode)
	}
	return response, bufio.NewReader(response.Body)
}

func TestEventsHandshakeCoalescingReconnectAndDisconnect(t *testing.T) {
	manager, source, handler := eventFixture(t, 10*time.Millisecond, 50*time.Millisecond)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	release := make(chan struct{})
	source.mu.Lock()
	source.gate = release
	source.mu.Unlock()
	response, reader := openEventStream(t, server.Client(), server.URL, "unknown-epoch:999", 3*time.Second)
	sub := <-source.subs
	// Headers already flushed, but subscribe is registered before the first
	// resync. A mutation in that gap must remain pending after the handshake.
	manager.InvalidateInstance()
	close(release)
	first, err := readEvent(reader)
	if err != nil || first.Name != "resync" || !first.HasID || first.ID != manager.ServerEpoch()+":0" || first.Retry != "3000" {
		t.Fatalf("initial event=%+v error=%v", first, err)
	}
	var initial lifecycle.UpdateNotice
	if err := json.Unmarshal(first.Data, &initial); err != nil || initial.ServerEpoch != manager.ServerEpoch() || len(initial.Domains) != 4 {
		t.Fatal("invalid initial resync data")
	}
	for _, header := range []struct{ key, value string }{{"Content-Type", "text/event-stream"}, {"Cache-Control", "no-cache"}, {"X-Accel-Buffering", "no"}, {serverEpochHeader, manager.ServerEpoch()}} {
		if response.Header.Get(header.key) != header.value {
			t.Fatalf("%s=%q", header.key, response.Header.Get(header.key))
		}
	}
	next, err := readEvent(reader)
	if err != nil || next.Name != "invalidated" || next.ID != manager.ServerEpoch()+":1" {
		t.Fatalf("pending handshake change=%+v error=%v", next, err)
	}
	for range 3 {
		manager.InvalidateInstance()
	}
	next, err = readEvent(reader)
	if err != nil || next.Name != "invalidated" || next.ID != manager.ServerEpoch()+":4" {
		t.Fatalf("coalesced update=%+v error=%v", next, err)
	}
	next, err = readEvent(reader)
	if err != nil || next.Name != "heartbeat" || next.HasID {
		t.Fatalf("idle heartbeat=%+v error=%v", next, err)
	}
	response.Body.Close()
	select {
	case <-sub.Done():
	case <-time.After(time.Second):
		t.Fatal("disconnected subscriber was retained")
	}
	source.mu.Lock()
	source.gate = nil
	source.mu.Unlock()
	response, reader = openEventStream(t, server.Client(), server.URL, first.ID, 3*time.Second)
	<-source.subs
	next, err = readEvent(reader)
	if err != nil || next.Name != "resync" || next.ID != manager.ServerEpoch()+":4" {
		t.Fatalf("reconnect tried replaying: %+v %v", next, err)
	}
	manager.CloseUpdates()
	for {
		_, err = readEvent(reader)
		if err != nil {
			break
		}
	}
	if !errors.Is(err, io.EOF) {
		t.Fatalf("closed stream ended with %v", err)
	}
}

func TestEventsHTTP1SurvivesIdlePastPerSendDeadline(t *testing.T) {
	manager, _, handler := eventFixture(t, time.Millisecond, 15*time.Second)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	response, reader := openEventStream(t, server.Client(), server.URL, "", 10*time.Second)
	if response.ProtoMajor != 1 {
		t.Fatal("fixture did not use HTTP/1")
	}
	if frame, err := readEvent(reader); err != nil || frame.Name != "resync" {
		t.Fatalf("resync=%+v error=%v", frame, err)
	}
	// This observation window verifies the first write after an idle interval,
	// not merely whether the socket stayed open without attempted writes.
	<-time.After(5100 * time.Millisecond)
	manager.InvalidateInstance()
	if frame, err := readEvent(reader); err != nil || frame.Name != "invalidated" {
		t.Fatalf("HTTP/1 idle write failed: %+v %v", frame, err)
	}
}

func TestEventsHTTP2SurvivesIdlePastPerSendDeadline(t *testing.T) {
	manager, _, handler := eventFixture(t, time.Millisecond, 15*time.Second)
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	response, reader := openEventStream(t, server.Client(), server.URL, "", 10*time.Second)
	if response.ProtoMajor != 2 {
		t.Fatal("fixture did not negotiate HTTP/2")
	}
	if frame, err := readEvent(reader); err != nil || frame.Name != "resync" {
		t.Fatalf("resync=%+v error=%v", frame, err)
	}
	// Intentional idle window: Huma's5s per-send deadline must have been cleared,
	// otherwise HTTP/2 resets the stream before the next15s heartbeat.
	<-time.After(5100 * time.Millisecond)
	manager.InvalidateInstance()
	if frame, err := readEvent(reader); err != nil || frame.Name != "invalidated" {
		t.Fatalf("idle stream expired: %+v %v", frame, err)
	}
}

type failingEventFlush struct {
	*httptest.ResponseRecorder
	flushes             int
	deadlines           []time.Time
	initialFlushBounded bool
}

func (w *failingEventFlush) SetWriteDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return nil
}
func (w *failingEventFlush) FlushError() error {
	w.flushes++
	if w.flushes == 1 {
		w.initialFlushBounded = len(w.deadlines) > 0 && !w.deadlines[len(w.deadlines)-1].IsZero()
	}
	if w.flushes >= 2 {
		return errors.New("fixture flush failed")
	}
	return nil
}

func TestEventsFlushFailureEndsSubscriptionAndClearsDeadline(t *testing.T) {
	_, source, handler := eventFixture(t, time.Millisecond, time.Second)
	writer := &failingEventFlush{ResponseRecorder: httptest.NewRecorder()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/api/v1/events", nil))
	}()
	sub := <-source.subs
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("flush failure did not release handler")
	}
	select {
	case <-sub.Done():
	default:
		t.Fatal("flush failure retained subscription")
	}
	if len(writer.deadlines) == 0 || !writer.deadlines[len(writer.deadlines)-1].IsZero() {
		t.Fatal("stream left an expired write deadline attached")
	}
	if !writer.initialFlushBounded {
		t.Fatal("initial header flush had no write bound")
	}
}

func TestEventsUnsupportedStreamingFailsBeforeSubscribing(t *testing.T) {
	_, source, handler := eventFixture(t, time.Millisecond, time.Second)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/events", nil))
	if response.Code != 503 {
		t.Fatalf("unsupported stream status=%d", response.Code)
	}
	select {
	case <-source.subs:
		t.Fatal("unsupported stream registered a subscriber")
	default:
	}
}

func TestLiveOpenAPIDocumentsStreamEpochAndSnapshotQuery(t *testing.T) {
	_, _, handler := eventFixture(t, time.Millisecond, time.Second)
	response := mutationRequest(t, handler, http.MethodGet, "/openapi.json", nil)
	if response.Code != 200 {
		t.Fatalf("OpenAPI status=%d", response.Code)
	}
	type operation struct {
		Parameters []struct {
			Name, In string
			Schema   struct{ Type string }
		}
		Responses map[string]struct {
			Headers map[string]json.RawMessage
			Content map[string]json.RawMessage
		}
	}
	var document struct {
		Paths map[string]struct{ Get, Put, Post operation }
	}
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/events", "/api/v1/instance", "/api/v1/instance/runtime", "/api/v1/instance/logs", "/api/v1/instance/preparation", "/api/v1/instance/configuration"} {
		if _, ok := document.Paths[path].Get.Responses["200"].Headers[serverEpochHeader]; !ok {
			t.Fatalf("%s lacks epoch header contract", path)
		}
	}
	for name, write := range map[string]operation{
		"configuration PUT": document.Paths["/api/v1/instance/configuration"].Put,
		"draft PUT":         document.Paths["/api/v1/instance/draft"].Put,
		"bootstrap POST":    document.Paths["/api/v1/instance/bootstrap"].Post,
	} {
		if _, ok := write.Responses["200"].Headers[serverEpochHeader]; !ok {
			t.Fatalf("%s lacks write provenance epoch contract", name)
		}
	}
	if _, ok := document.Paths["/api/v1/events"].Get.Responses["200"].Content["text/event-stream"]; !ok {
		t.Fatal("events is documented as ordinary JSON")
	}
	found := false
	for _, parameter := range document.Paths["/api/v1/instance/logs"].Get.Parameters {
		if parameter.Name == "snapshot" && parameter.In == "query" && parameter.Schema.Type == "boolean" {
			found = true
		}
	}
	if !found {
		t.Fatal("snapshot query is missing from the contract")
	}
	response = mutationRequest(t, handler, http.MethodGet, "/api/v1/unknown-live-route", nil)
	if response.Code != 404 || strings.Contains(response.Body.String(), "data-sveltekit") {
		t.Fatal("unknown live API route fell through to SPA")
	}
}

func TestLiveHTTPHeadersAndRetainedLogSnapshot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("large log fixture executes a POSIX shell")
	}
	manager, _, handler := eventFixture(t, time.Millisecond, time.Second)
	_, err := manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="sh"
args=["-c", 'i=0; while [ "$i" -lt 11000 ]; do echo "line-$i"; i=$((i+1)); done']
[process.stop]
method="kill"
`})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if manager.Runtime().PID != 0 {
			_ = manager.Stop(context.Background())
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for {
		lines := manager.LogSnapshot().Lines
		if len(lines) == 10000 && lines[len(lines)-1] == "[Rootlet] Server stopped" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("owned log producer did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	for _, path := range []string{"/api/v1/instance", "/api/v1/instance/runtime", "/api/v1/instance/logs", "/api/v1/instance/logs?snapshot=true", "/api/v1/instance/logs?snapshot=true&after=1", "/api/v1/instance/logs?after=invalid"} {
		response := mutationRequest(t, handler, http.MethodGet, path, nil)
		if response.Header().Get(serverEpochHeader) != manager.ServerEpoch() {
			t.Fatalf("%s lacks Manager epoch", path)
		}
		switch {
		case strings.Contains(path, "after=1"), strings.Contains(path, "invalid"):
			if response.Code != 400 {
				t.Fatalf("%s status=%d", path, response.Code)
			}
		case strings.Contains(path, "snapshot=true"):
			var batch lifecycle.LogBatch
			if err := json.Unmarshal(response.Body.Bytes(), &batch); err != nil || len(batch.Lines) != 10000 || !batch.Reset || batch.HasMore || batch.Cursor != manager.LogSnapshot().Cursor {
				t.Fatal("snapshot did not return retained lines/cursor atomically")
			}
		case path == "/api/v1/instance/logs":
			var batch lifecycle.LogBatch
			if err := json.Unmarshal(response.Body.Bytes(), &batch); err != nil || len(batch.Lines) != 1000 || !batch.HasMore {
				t.Fatal("default incremental batch contract changed")
			}
		default:
			if response.Code != 200 {
				t.Fatalf("%s status=%d", path, response.Code)
			}
		}
	}
	other, _, _ := eventFixture(t, time.Millisecond, time.Second)
	if other.ServerEpoch() == manager.ServerEpoch() {
		t.Fatal("new Manager reused a server epoch")
	}
}

type constrainedEventConn struct {
	net.Conn
	errors   *atomic.Int32
	timeouts *atomic.Int32
}

func (c *constrainedEventConn) Write(data []byte) (int, error) {
	n, err := c.Conn.Write(data)
	if err != nil {
		c.errors.Add(1)
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			c.timeouts.Add(1)
		}
	}
	return n, err
}
func (c *constrainedEventConn) SetWriteDeadline(deadline time.Time) error {
	if !deadline.IsZero() && time.Until(deadline) > 40*time.Millisecond {
		deadline = time.Now().Add(40 * time.Millisecond)
	}
	return c.Conn.SetWriteDeadline(deadline)
}

type constrainedEventListener struct {
	net.Listener
	errors   atomic.Int32
	timeouts atomic.Int32
}

func (l *constrainedEventListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetWriteBuffer(1024)
	}
	return &constrainedEventConn{Conn: conn, errors: &l.errors, timeouts: &l.timeouts}, nil
}

func TestEventsSocketBackpressureDoesNotBlockOtherSubscribers(t *testing.T) {
	manager, source, handler := eventFixture(t, time.Millisecond, time.Millisecond)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	limited := &constrainedEventListener{Listener: listener}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(limited) }()
	t.Cleanup(func() { manager.CloseUpdates(); server.Close() })
	conn, err := net.DialTCP("tcp", nil, listener.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(1024)
	if _, err := fmt.Fprintf(conn, "GET /api/v1/events HTTP/1.1\r\nHost: %s\r\n\r\n", listener.Addr()); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReaderSize(conn, 128), nil)
	if err != nil || response.StatusCode != 200 {
		t.Fatal("slow client did not establish stream")
	}
	slow := <-source.subs
	_, reader := openEventStream(t, http.DefaultClient, "http://"+listener.Addr().String(), "", 5*time.Second)
	fast := <-source.subs
	if frame, err := readEvent(reader); err != nil || frame.Name != "resync" {
		t.Fatal("healthy subscriber did not synchronize")
	}
	manager.InvalidateInstance()
	for {
		frame, err := readEvent(reader)
		if err != nil {
			t.Fatal(err)
		}
		if frame.Name == "invalidated" {
			var notice lifecycle.UpdateNotice
			_ = json.Unmarshal(frame.Data, &notice)
			if !slices.Equal(notice.Domains, []string{"instance"}) {
				t.Fatal("healthy client lost mutation")
			}
			break
		}
	}
	// Continue draining the healthy stream while only the slow peer stalls.
	go func() {
		for {
			if _, err := readEvent(reader); err != nil {
				return
			}
		}
	}()
	// Deliberately stop reading only the slow socket; heartbeats fill the small
	// native buffers. Its real socket timeout must release just that subscriber.
	select {
	case <-slow.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("stalled socket retained subscriber past its bounded write")
	}
	if limited.errors.Load() == 0 || limited.timeouts.Load() == 0 {
		t.Fatal("fixture did not exercise a socket write failure")
	}
	select {
	case <-fast.Done():
		t.Fatal("slow client terminated the healthy stream")
	default:
	}
}
