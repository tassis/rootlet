package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

func TestPreparationSnapshotIndependentReadAndHeaders(t *testing.T) {
	manager, _, handler := eventFixture(t, time.Millisecond, time.Second)
	read := func() lifecycle.PreparationSnapshot {
		t.Helper()
		response := mutationRequest(t, handler, http.MethodGet, "/api/v1/instance/preparation", nil)
		if response.Code != 200 || response.Header().Get(serverEpochHeader) != manager.ServerEpoch() || response.Header().Get("Cache-Control") != "no-cache" {
			t.Fatal("preparation response missing live read contract")
		}
		var result lifecycle.PreparationSnapshot
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(response.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		if result.Preparation == nil && string(fields["preparation"]) != "null" {
			t.Fatal("absent progress must be explicit null")
		}
		if _, ok := fields["status"]; ok {
			t.Fatal("progress endpoint returned Runtime")
		}
		return result
	}
	if read().Preparation != nil {
		t.Fatal("new Manager invented progress")
	}
	_, err := manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"cat\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Prepare(); err != nil {
		t.Fatal(err)
	}
	sub := manager.SubscribeUpdates()
	defer sub.Close()
	for range 20 {
		progress := read().Preparation
		if progress == nil || progress.State != "succeeded" || progress.Percent != 100 || manager.Runtime().PID != 0 {
			t.Fatal("read lost terminal progress or started a game")
		}
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("progress reads emitted invalidations")
	}
}
