package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/sse"
	"github.com/tassis/rootlet/internal/lifecycle"
)

const serverEpochHeader = "X-Rootlet-Epoch"

type updateSource interface {
	ServerEpoch() string
	SubscribeUpdates() *lifecycle.UpdateSubscription
}

// Huma maps Go types to event names, so these must be distinct defined types.
type resyncEvent lifecycle.UpdateNotice
type invalidatedEvent lifecycle.UpdateNotice
type heartbeatEvent struct {
	ServerEpoch string `json:"serverEpoch"`
}
type eventsInput struct {
	LastEventID string `header:"Last-Event-ID" doc:"Advisory only; every connection resynchronizes without replaying events."`
}

type eventHandler struct {
	source    updateSource
	coalesce  time.Duration
	heartbeat time.Duration
}

func registerEvents(api huma.API, source updateSource) {
	(&eventHandler{source: source, coalesce: 100 * time.Millisecond, heartbeat: 15 * time.Second}).register(api)
}

func (h *eventHandler) register(api huma.API) {
	sse.Register(api, huma.Operation{
		OperationID: "instance-live-events", Method: http.MethodGet, Path: "/api/v1/events",
		Summary:   "Subscribe to live snapshot invalidations",
		Responses: map[string]*huma.Response{"200": {Description: "Live invalidations; fetch HTTP snapshots after each resync.", Headers: map[string]*huma.Param{serverEpochHeader: {Schema: &huma.Schema{Type: huma.TypeString}}}}},
	}, map[string]any{"resync": resyncEvent{}, "invalidated": invalidatedEvent{}, "heartbeat": heartbeatEvent{}},
		func(ctx context.Context, _ *eventsInput, send sse.Sender) { h.stream(ctx, send) })
}

func (h *eventHandler) stream(ctx context.Context, send sse.Sender) {
	failed, _ := ctx.Value(eventWriteFailureKey{}).(<-chan struct{})
	select {
	case <-ctx.Done():
		return
	case <-failed:
		return
	default:
	}
	sub := h.source.SubscribeUpdates()
	defer sub.Close()
	select {
	case <-sub.Done():
		return
	case <-ctx.Done():
		return
	default:
	}
	initial := sub.Initial()
	if err := send(sse.Message{IDString: initial.ID(), Retry: 3000, Data: resyncEvent(initial)}); err != nil {
		return
	}
	heartbeat := time.NewTicker(h.heartbeat)
	defer heartbeat.Stop()
	var batch *time.Timer
	var batchReady <-chan time.Time
	defer func() {
		if batch != nil {
			batch.Stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Done():
			return
		case <-failed:
			return
		case <-sub.Wake():
			if batchReady == nil {
				if batch == nil {
					batch = time.NewTimer(h.coalesce)
				} else {
					batch.Reset(h.coalesce)
				}
				batchReady = batch.C
			}
		case <-batchReady:
			batchReady = nil
			if notice, ok := sub.Take(); ok {
				if err := send(sse.Message{IDString: notice.ID(), Data: invalidatedEvent(notice)}); err != nil {
					return
				}
			}
		case <-heartbeat.C:
			if err := send.Data(heartbeatEvent{ServerEpoch: h.source.ServerEpoch()}); err != nil {
				return
			}
		}
	}
}

type eventWriteFailureKey struct{}

// Huma v2.41 sets a deadline per send but neither clears it after Flush nor
// reports Flush errors. Clear it to keep idle HTTP/2 streams alive, and signal
// failed flushes so the subscription exits without waiting for another event.
type eventWriter struct {
	http.ResponseWriter
	control *http.ResponseController
	failed  chan struct{}
	err     error
}

func (w *eventWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *eventWriter) Write(data []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	return w.ResponseWriter.Write(data)
}
func (w *eventWriter) SetWriteDeadline(deadline time.Time) error {
	return w.control.SetWriteDeadline(deadline)
}
func (w *eventWriter) Flush() {
	err := w.control.Flush()
	clearErr := w.control.SetWriteDeadline(time.Time{})
	if err == nil {
		err = clearErr
	}
	if err != nil && w.err == nil {
		w.err = err
		close(w.failed)
	}
}

func liveResponses(source updateSource) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/v1/") {
				w.Header().Set(serverEpochHeader, source.ServerEpoch())
			}
			if r.Method != http.MethodGet {
				next.ServeHTTP(w, r)
				return
			}
			switch r.URL.Path {
			case "/api/v1/instance", "/api/v1/instance/runtime", "/api/v1/instance/logs", "/api/v1/instance/preparation", "/api/v1/events":
				w.Header().Set(serverEpochHeader, source.ServerEpoch())
				w.Header().Set("Cache-Control", "no-cache")
			}
			if r.URL.Path != "/api/v1/events" {
				next.ServeHTTP(w, r)
				return
			}
			control := http.NewResponseController(w)
			if err := control.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
				http.Error(w, "Live updates require bounded streaming writes", http.StatusServiceUnavailable)
				return
			}
			// Keep the initial header flush bounded too. eventWriter.Flush clears
			// it; this defer also covers an early validation/non-stream response.
			defer control.SetWriteDeadline(time.Time{})
			w.Header().Set("X-Accel-Buffering", "no")
			writer := &eventWriter{ResponseWriter: w, control: control, failed: make(chan struct{})}
			ctx := context.WithValue(r.Context(), eventWriteFailureKey{}, (<-chan struct{})(writer.failed))
			next.ServeHTTP(writer, r.WithContext(ctx))
		})
	}
}
