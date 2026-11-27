package lifecycle

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tassis/rootlet/internal/store/serverstate"
)

func preparationUpdateFixture(t *testing.T) (*Manager, *UpdateSubscription) {
	t.Helper()
	m, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.CloseUpdates)
	sub := m.SubscribeUpdates()
	if err := m.beginPreparation(); err != nil {
		t.Fatal(err)
	}
	m.initializePreparation(context.Background(), serverstate.Document{Definition: localExecDefinition("cat", "stop")})
	m.updatePreparationStep("load-instance", preparationRunning, "Download fixture", 0, 1000, "bytes")
	sub.Take()
	return m, sub
}

func TestPreparationUpdatesThrottleBytesAndKeepTrailingLatest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, sub := preparationUpdateFixture(t)
		for i := int64(1); i <= 100; i++ {
			m.updatePreparationStep("load-instance", preparationRunning, "Download fixture", i, 1000, "bytes")
		}
		if _, ok := sub.Take(); ok {
			t.Fatal("byte burst bypassed limiter")
		}
		progress := m.Preparation().Preparation
		if progress.Steps[0].Completed != 100 || m.Runtime().Preparation.Steps[0].Completed != 100 {
			t.Fatal("notification throttle delayed actual measured state")
		}
		progress.Steps[0].Completed = -1
		if m.Preparation().Preparation.Steps[0].Completed != 100 {
			t.Fatal("snapshot aliases mutable steps")
		}
		time.Sleep(999 * time.Millisecond)
		synctest.Wait()
		if _, ok := sub.Take(); ok {
			t.Fatal("progress notice arrived before one second")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if notice, ok := sub.Take(); !ok || !slices.Equal(notice.Domains, []string{"preparation"}) {
			t.Fatalf("trailing notice=%+v %v", notice, ok)
		}
		for i := int64(101); i <= 200; i++ {
			m.updatePreparationStep("load-instance", preparationRunning, "Download fixture", i, 1000, "bytes")
		}
		if _, ok := sub.Take(); ok {
			t.Fatal("next burst bypassed interval")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if notice, ok := sub.Take(); !ok || !slices.Equal(notice.Domains, []string{"preparation"}) || m.Preparation().Preparation.Steps[0].Completed != 200 {
			t.Fatal("last update without another producer call was lost")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if _, ok := sub.Take(); ok {
			t.Fatal("idle progress generated periodic notifications")
		}
	})
}

func TestPreparationUpdatesBoundariesCancelTrailingAndLeaveRuntimeImmediate(t *testing.T) {
	for _, boundary := range []string{"step", "success", "failure", "reset", "retry", "close"} {
		t.Run(boundary, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, sub := preparationUpdateFixture(t)
				m.updatePreparationStep("load-instance", preparationRunning, "Download fixture", 1, 1000, "bytes")
				m.notifyUpdates(UpdateRuntime)
				if notice, ok := sub.Take(); !ok || !slices.Equal(notice.Domains, []string{"runtime"}) {
					t.Fatal("progress limiter delayed runtime")
				}
				switch boundary {
				case "step":
					m.updatePreparationStep("load-instance", preparationCompleted, "Verified fixture", 1000, 1000, "bytes")
				case "success", "retry":
					m.finishPreparationProgress(nil)
				case "failure":
					m.finishPreparationProgress(errors.New("fixture failure"))
				case "reset":
					m.clearPreparationHistory()
				case "close":
					m.CloseUpdates()
				}
				if boundary != "close" {
					notice, ok := sub.Take()
					if !ok || !slices.Contains(notice.Domains, "preparation") {
						t.Fatal("boundary was throttled")
					}
					if boundary == "reset" && !slices.Equal(notice.Domains, []string{"instance", "preparation"}) {
						t.Fatalf("progress-only reset invalidated Runtime: %+v", notice)
					}
				}
				if boundary == "retry" {
					m.finishPreparation()
					if err := m.beginPreparation(); err != nil {
						t.Fatal(err)
					}
					sub.Take()
					if m.Preparation().Preparation.Attempt != 2 {
						t.Fatal("retry did not replace prior attempt")
					}
				}
				time.Sleep(2 * time.Second)
				synctest.Wait()
				if _, ok := sub.Take(); ok {
					t.Fatal("retired progress timer notified after boundary")
				}
				if m.preparationUpdates.timer != nil {
					t.Fatal("boundary retained a timer")
				}
			})
		})
	}
}

func TestPreparationUpdatesSerializePublishBeforeReset(t *testing.T) {
	m, sub := preparationUpdateFixture(t)
	m.updatePreparationStep("load-instance", preparationRunning, "Download fixture", 1, 1000, "bytes")
	m.mu.Lock()
	generation := m.preparationUpdates.generation
	m.preparationUpdates.timer.Stop()
	m.mu.Unlock()

	// Block the callback at actual notifier publication, after it validates and
	// drops Manager.mu. A reset cannot retire that generation in this window.
	m.updates.mu.Lock()
	var once sync.Once
	unlock := func() { once.Do(m.updates.mu.Unlock) }
	defer unlock()
	flushed := make(chan struct{})
	go func() { m.flushPreparationUpdate(generation); close(flushed) }()
	deadline := time.Now().Add(time.Second)
	for {
		m.mu.Lock()
		validated := m.preparationUpdates.timer == nil
		m.mu.Unlock()
		if validated {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("callback did not reach publication")
		}
		runtime.Gosched()
	}
	if m.preparationUpdates.gate.TryLock() {
		m.preparationUpdates.gate.Unlock()
		t.Fatal("callback released publication ownership before publishing")
	}
	reset := make(chan struct{})
	go func() { m.clearPreparationHistory(); close(reset) }()
	m.mu.Lock()
	cleared := m.preparation == nil
	m.mu.Unlock()
	if cleared {
		t.Fatal("reset passed an unpublished callback")
	}
	unlock()
	for _, done := range []chan struct{}{flushed, reset} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("progress publication/reset did not drain")
		}
	}
	if notice, ok := sub.Take(); !ok || !slices.Equal(notice.Domains, []string{"instance", "preparation"}) {
		t.Fatal("reset generated unrelated runtime work")
	}
	if m.Preparation().Preparation != nil {
		t.Fatal("reset failed to clear progress")
	}
}

func TestPreparationUpdatesAlreadyFiredTimerCannotNotifyAfterReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, sub := preparationUpdateFixture(t)
		m.updatePreparationStep("load-instance", preparationRunning, "Download fixture", 1, 1000, "bytes")
		m.mu.Lock()
		generation := m.preparationUpdates.generation
		m.cancelPreparationUpdateLocked()
		m.preparation = nil
		m.mu.Unlock()
		// Model a callback already dispatched when Stop was called.
		m.flushPreparationUpdate(generation)
		synctest.Wait()
		if _, ok := sub.Take(); ok {
			t.Fatal("already fired callback bypassed generation fence")
		}
	})
}
