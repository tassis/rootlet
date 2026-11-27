package lifecycle

import (
	"context"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

func TestUpdatesRegisterBeforeResyncAndKeepConcurrentChanges(t *testing.T) {
	n := newUpdateNotifier()
	sub := n.subscribe()
	defer sub.Close()
	initial := sub.Initial()
	n.publish(UpdateLogs)
	n.publish(UpdateInstance)
	notice, ok := sub.Take()
	if !ok || !reflect.DeepEqual(notice.Domains, []string{"logs", "instance"}) || notice.Sequence != "2" {
		t.Fatalf("pending updates = %+v, %v", notice, ok)
	}
	if initial.ServerEpoch == "" || initial.ServerEpoch != notice.ServerEpoch || initial.Sequence != "0" || len(initial.Domains) != 4 {
		t.Fatalf("invalid initial resync = %+v", initial)
	}
	initial.Domains[0] = "mutated by subscriber"
	if sub.Initial().Domains[0] != "runtime" {
		t.Fatal("initial resync shares mutable data with caller")
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("consumed pending update twice")
	}
	n.publish(UpdateRuntime)
	select {
	case <-sub.Wake():
	default:
		t.Fatal("publish after take lost its wakeup")
	}
	if notice, ok := sub.Take(); !ok || notice.Sequence != "3" || !slices.Equal(notice.Domains, []string{"runtime"}) {
		t.Fatalf("next update = %+v, %v", notice, ok)
	}
	if n.epoch == newUpdateNotifier().epoch {
		t.Fatal("different managers reused an epoch")
	}
}

func TestUpdatesSlowSubscriberIsBoundedAndDoesNotBlockOthers(t *testing.T) {
	n := newUpdateNotifier()
	slow, fast := n.subscribe(), n.subscribe()
	defer slow.Close()
	defer fast.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 10_000 {
			n.publish(UpdateRuntime)
			n.publish(UpdateLogs)
			n.publish(UpdateInstance)
			fast.Take()
		}
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("slow subscriber blocked publishing")
	}
	if len(slow.wake) != 1 || cap(slow.wake) != 1 {
		t.Fatal("slow subscriber accumulated an unbounded queue")
	}
	if notice, ok := slow.Take(); !ok || len(notice.Domains) != 3 || notice.Sequence != "30000" {
		t.Fatalf("coalescing lost a domain: %+v, %v", notice, ok)
	}
}

func TestUpdatesConcurrentTakeNeverErasesNewDomains(t *testing.T) {
	n := newUpdateNotifier()
	for range 500 {
		sub := n.subscribe()
		n.publish(UpdateRuntime)
		var first UpdateNotice
		var workers sync.WaitGroup
		workers.Go(func() { first, _ = sub.Take() })
		workers.Go(func() { n.publish(UpdateLogs | UpdateInstance) })
		workers.Wait()
		last, _ := sub.Take()
		for _, domain := range []string{"runtime", "logs", "instance"} {
			if !slices.Contains(first.Domains, domain) && !slices.Contains(last.Domains, domain) {
				t.Fatalf("take erased %s: first=%+v last=%+v", domain, first, last)
			}
		}
		sub.Close()
	}
}

func TestUpdatesCloseAndPublishAreSafeAndIdempotent(t *testing.T) {
	n := newUpdateNotifier()
	var workers sync.WaitGroup
	for range 100 {
		workers.Go(func() {
			sub := n.subscribe()
			n.publish(allUpdateDomains)
			sub.Take()
			sub.Close()
			sub.Close()
			<-sub.Done()
		})
	}
	workers.Go(func() { n.close(); n.close() })
	workers.Wait()
	sub := n.subscribe()
	select {
	case <-sub.Done():
	default:
		t.Fatal("subscription after shutdown did not terminate")
	}
	if _, ok := sub.Take(); ok || len(n.subscribers) != 0 {
		t.Fatal("closed notifier retained active state")
	}
	n.publish(allUpdateDomains)
}

func TestUpdatesPreparationPublishesOnlyChanges(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := manager.SubscribeUpdates()
	defer sub.Close()
	if err := manager.beginPreparation(); err != nil {
		t.Fatal(err)
	}
	if notice, ok := sub.Take(); !ok || !slices.Equal(notice.Domains, []string{"runtime", "preparation"}) {
		t.Fatalf("begin preparation = %+v, %v", notice, ok)
	}
	manager.initializePreparation(context.Background(), serverstate.Document{Definition: localExecDefinition("cat", "stop")})
	if _, ok := sub.Take(); !ok {
		t.Fatal("preparation initialization did not publish")
	}
	manager.updatePreparationStep("load-instance", preparationRunning, "Reading fixture", 1, 2, "bytes")
	if _, ok := sub.Take(); !ok {
		t.Fatal("changed progress did not publish")
	}
	manager.updatePreparationStep("load-instance", preparationRunning, "Reading fixture", 1, 2, "bytes")
	manager.updatePreparationStep("not-a-real-step", preparationRunning, "Unknown", 1, 2, "bytes")
	if _, ok := sub.Take(); ok {
		t.Fatal("unchanged or unknown progress step published")
	}
	manager.finishPreparationProgress(nil)
	if notice, ok := sub.Take(); !ok || !slices.Contains(notice.Domains, "instance") {
		t.Fatal("completion did not invalidate readiness")
	}
	manager.finishPreparationProgress(nil)
	if _, ok := sub.Take(); ok {
		t.Fatal("duplicate finish published again")
	}
	manager.finishPreparation()
	if _, ok := sub.Take(); !ok || manager.Runtime().Status != "offline" {
		t.Fatal("preparation exit did not publish the final offline state")
	}
}

func TestUpdatesRealProcessStartStopAndLogs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes POSIX cat")
	}
	root := t.TempDir()
	definition := localExecDefinition("cat", "stop")
	definition.Process.Stop = server.StopPolicy{Method: "kill"}
	saveLocalDefinition(t, root, definition, server.LocalState{})
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if manager.Runtime().PID != 0 {
			_ = manager.Stop(context.Background())
			waitForOffline(t, manager)
		}
	})
	sub := manager.SubscribeUpdates()
	defer sub.Close()
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	notice, ok := sub.Take()
	for _, domain := range []string{"runtime", "logs", "instance"} {
		if !ok || !slices.Contains(notice.Domains, domain) {
			t.Fatalf("start omitted %s: %+v", domain, notice)
		}
	}
	if err := manager.SendCommand(context.Background(), "fixture-log-marker"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for !slices.Contains(manager.LogSnapshot().Lines, "fixture-log-marker") {
		select {
		case <-sub.Wake():
			sub.Take()
		case <-deadline:
			t.Fatal("stdout append did not wake the log reader")
		}
	}
	sub.Take()
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForOffline(t, manager)
	if notice, ok := sub.Take(); !ok || !slices.Contains(notice.Domains, "runtime") || !slices.Contains(notice.Domains, "instance") {
		t.Fatalf("stop/exit failed to publish: %+v, %v", notice, ok)
	}
}

func TestUpdatesNaturalExitPublishesAfterEarlierNoticesAreDrained(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes a POSIX shell")
	}
	root := t.TempDir()
	definition := localExecDefinition("sh", "stop")
	definition.Process.Exec.Args = []string{"-c", "read line; exit 0"}
	definition.Process.Stop = server.StopPolicy{Method: "kill"}
	saveLocalDefinition(t, root, definition, server.LocalState{})
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if manager.Runtime().PID != 0 {
			_ = manager.Stop(context.Background())
			waitForOffline(t, manager)
		}
	})
	sub := manager.SubscribeUpdates()
	defer sub.Close()
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	sub.Take() // Drain start/progress; there will be no Stop transition to mask exit.
	if err := manager.SendCommand(context.Background(), "finish"); err != nil {
		t.Fatal(err)
	}
	waitForOffline(t, manager)
	if notice, ok := sub.Take(); !ok || !slices.Contains(notice.Domains, "runtime") || !slices.Contains(notice.Domains, "instance") {
		t.Fatalf("natural exit did not invalidate runtime and readiness: %+v, %v", notice, ok)
	}
}
