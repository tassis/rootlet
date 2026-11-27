package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

type observationConsole struct {
	calls          atomic.Int32
	mu             sync.Mutex
	settings       provider.ConsoleSettings
	settingsRead   chan provider.ConsoleSettings
	observation    provider.ConsoleObservation
	failure        error
	gate           <-chan struct{}
	executeGate    <-chan struct{}
	executeEntered chan struct{}
	entered        chan provider.ConsoleSettings
	active         atomic.Int32
	maximum        atomic.Int32
	closed         atomic.Int32
}

func (c *observationConsole) Settings() provider.ConsoleSettings {
	c.mu.Lock()
	settings, read := c.settings, c.settingsRead
	c.mu.Unlock()
	if read != nil {
		select {
		case read <- settings:
		default:
		}
	}
	return settings
}
func (c *observationConsole) Query(ctx context.Context, settings provider.ConsoleSettings) (provider.ConsoleObservation, error) {
	c.calls.Add(1)
	active := c.active.Add(1)
	defer c.active.Add(-1)
	for old := c.maximum.Load(); active > old && !c.maximum.CompareAndSwap(old, active); old = c.maximum.Load() {
	}
	c.mu.Lock()
	gate, observation, failure := c.gate, c.observation, c.failure
	if observation.Players != nil {
		observation.Players = append([]string{}, observation.Players...)
	}
	c.mu.Unlock()
	c.entered <- settings
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return provider.ConsoleObservation{}, ctx.Err()
		}
	}
	return observation, failure
}
func (c *observationConsole) Execute(ctx context.Context, _ provider.ConsoleSettings, _ string) (string, error) {
	c.mu.Lock()
	gate := c.executeGate
	c.mu.Unlock()
	c.executeEntered <- struct{}{}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "Fixture response", nil
}
func (*observationConsole) RequestStop(context.Context, provider.ConsoleSettings) error {
	return errors.New("use fixture process stop policy")
}
func (c *observationConsole) ObserveReply(string, string) (provider.ConsoleObservation, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.observation, true
}
func (c *observationConsole) Close() error { c.closed.Add(1); return nil }

func newObservationConsole() *observationConsole {
	return &observationConsole{
		settings:       provider.ConsoleSettings{Enabled: true, Address: "fixture", Password: "fixture"},
		observation:    provider.ConsoleObservation{Players: []string{"Fixture"}, PlayerCount: 1, MaxPlayers: 20},
		entered:        make(chan provider.ConsoleSettings, 256),
		executeEntered: make(chan struct{}, 256),
	}
}

func observationManager(t *testing.T, console *observationConsole, launch provider.LaunchProvider) *Manager {
	t.Helper()
	root := t.TempDir()
	definition := localExecDefinition("cat", "stop")
	definition.Process.Stop = server.StopPolicy{Method: "kill"}
	saveLocalDefinition(t, root, definition, server.LocalState{})
	store, err := serverstate.New(root)
	if err != nil {
		t.Fatal(err)
	}
	services := provider.Services{Kind: "generic-server", Launch: launch}
	if console != nil {
		services.Console = console
	}
	manager, err := New(root, Dependencies{Store: store, Configuration: serverconfig.NewService(store), Game: services})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := manager.StopObserver(ctx); err != nil {
			t.Error(err)
		}
		if manager.Runtime().PID != 0 {
			_ = manager.Stop(context.Background())
			waitForOffline(t, manager)
		}
	})
	return manager
}

func TestObserverConcurrentExplicitRefreshRemainsUsable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		console := newObservationConsole()
		console.gate = release
		manager := observationManager(t, console, nil)
		var workers sync.WaitGroup
		workers.Go(func() { manager.Refresh(context.Background()) })
		synctest.Wait()
		if console.calls.Load() != 1 {
			t.Fatal("initial observation did not reach the Console")
		}
		// Move past the old time gate while the first query is still in flight.
		time.Sleep(1600 * time.Millisecond)
		workers.Go(func() { manager.Refresh(context.Background()) })
		synctest.Wait()
		if console.calls.Load() != 1 {
			t.Fatal("second waiter started an overlapping Console query")
		}
		close(release)
		workers.Wait()
		if snapshot := manager.Runtime(); !snapshot.RCON.Connected || len(snapshot.Players) != 1 || snapshot.PID != 0 {
			t.Fatalf("explicit observation lost data or fabricated ownership: %+v", snapshot)
		}
	})
}

func TestObserverWaiterCancellationDoesNotOwnSharedQuery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console := newObservationConsole()
		release := make(chan struct{})
		console.gate = release
		manager := observationManager(t, console, nil)
		ctx, cancel := context.WithCancel(context.Background())
		first, second := make(chan error, 1), make(chan error, 1)
		go func() { first <- manager.FreshObservation(ctx) }()
		synctest.Wait()
		go func() { second <- manager.FreshObservation(context.Background()) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Fatalf("waiter error = %v", err)
		}
		if console.calls.Load() != 1 || console.active.Load() != 1 {
			t.Fatal("cancelled waiter cancelled or duplicated the shared query")
		}
		close(release)
		synctest.Wait()
		if err := <-second; err != nil {
			t.Fatal(err)
		}
		if !manager.Runtime().RCON.PlayersKnown || console.closed.Load() != 0 {
			t.Fatal("query result lost or shared Console closed")
		}
	})
}

func TestObserverKeyChurnKeepsOneExecutingQueryAndLatestDesiredKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console := newObservationConsole()
		release := make(chan struct{})
		console.gate = release
		manager := observationManager(t, console, nil)
		first := make(chan error, 1)
		go func() { first <- manager.FreshObservation(context.Background()) }()
		synctest.Wait()
		var waiters sync.WaitGroup
		for index := range 20 {
			console.mu.Lock()
			console.settings.Address = fmt.Sprintf("latest-%d", index)
			console.mu.Unlock()
			waiters.Go(func() { _ = manager.FreshObservation(context.Background()) })
			synctest.Wait()
		}
		if console.calls.Load() != 1 {
			t.Fatal("key churn started more in-flight queries")
		}
		console.mu.Lock()
		console.gate = nil
		console.mu.Unlock()
		close(release)
		synctest.Wait()
		waiters.Wait()
		if !errors.Is(<-first, errObservationStale) {
			t.Fatal("obsolete query was accepted")
		}
		if console.maximum.Load() != 1 || console.calls.Load() != 2 || manager.Runtime().RCON.Address != "latest-19" {
			t.Fatalf("queries=%d maximum=%d runtime=%+v", console.calls.Load(), console.maximum.Load(), manager.Runtime())
		}
	})
}

func TestObserverBackoffWithoutSubscribersAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console := newObservationConsole()
		console.failure = errors.New("fixture offline")
		manager := observationManager(t, console, nil)
		if err := manager.StartObserver(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := manager.StartObserver(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if console.calls.Load() != 1 {
			t.Fatal("observer started more than once")
		}
		for index, delay := range []time.Duration{2, 4, 8, 16, 30} {
			time.Sleep(delay * time.Second)
			synctest.Wait()
			if got := console.calls.Load(); got != int32(index+2) {
				t.Fatalf("backoff after %ds made %d queries, want %d", delay, got, index+2)
			}
		}
		console.mu.Lock()
		console.failure = nil
		console.mu.Unlock()
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if !manager.Runtime().RCON.Connected {
			t.Fatal("observer did not recover")
		}
		before := console.calls.Load()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if console.calls.Load() != before+1 {
			t.Fatal("recovery did not restore the normal interval")
		}
		if err := manager.StopObserver(context.Background()); err != nil {
			t.Fatal(err)
		}
		before = console.calls.Load()
		time.Sleep(60 * time.Second)
		synctest.Wait()
		if console.calls.Load() != before || console.closed.Load() != 0 {
			t.Fatal("shutdown kept polling or closed a shared Console before HTTP drain")
		}
	})
}

func TestObserverConfigurationWakeResetsPreviousFailureBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console := newObservationConsole()
		console.failure = errors.New("fixture offline")
		manager := observationManager(t, console, nil)
		if err := manager.StartObserver(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for _, delay := range []time.Duration{2, 4, 8, 16} {
			time.Sleep(delay * time.Second)
			synctest.Wait()
		}
		before := console.calls.Load()
		manager.InvalidateInstance()
		synctest.Wait()
		if console.calls.Load() != before+1 {
			t.Fatal("configuration wake did not query immediately")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if console.calls.Load() != before+2 {
			t.Fatal("new configuration inherited the old30s backoff")
		}
	})
}

func TestObserverKnownEmptyUnknownAndSemanticNotifications(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console := newObservationConsole()
		manager := observationManager(t, console, nil)
		sub := manager.SubscribeUpdates()
		defer sub.Close()
		if err := manager.FreshObservation(context.Background()); err != nil {
			t.Fatal(err)
		}
		sub.Take()
		time.Sleep(time.Second)
		if err := manager.FreshObservation(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, ok := sub.Take(); ok {
			t.Fatal("LastCheck alone generated an invalidation")
		}
		console.mu.Lock()
		console.observation = provider.ConsoleObservation{Warning: "unrecognized fixture roster"}
		console.mu.Unlock()
		if err := manager.FreshObservation(context.Background()); err != nil {
			t.Fatal(err)
		}
		if state := manager.Runtime(); !state.RCON.Connected || state.RCON.PlayersKnown || len(state.Players) != 0 {
			t.Fatalf("unknown roster looked fresh: %+v", state)
		}
		if _, ok := sub.Take(); !ok {
			t.Fatal("unknown transition did not notify")
		}
		console.mu.Lock()
		console.observation = provider.ConsoleObservation{Players: []string{}, MaxPlayers: 12}
		console.mu.Unlock()
		if err := manager.FreshObservation(context.Background()); err != nil {
			t.Fatal(err)
		}
		if state := manager.Runtime(); !state.RCON.PlayersKnown || len(state.Players) != 0 || state.MaxPlayers != 12 {
			t.Fatalf("valid empty roster treated as unavailable: %+v", state)
		}
		console.mu.Lock()
		console.failure = errors.New("fixture connection failure")
		console.mu.Unlock()
		if err := manager.FreshObservation(context.Background()); err == nil {
			t.Fatal("failed observation returned success")
		}
		if state := manager.Runtime(); state.RCON.Connected || state.RCON.PlayersKnown || len(state.Players) != 0 {
			t.Fatalf("failed query retained player data: %+v", state)
		}
	})
}

type observationLaunch struct {
	launchGuard
	inspections atomic.Int32
	maximum     int
}

func (l *observationLaunch) Inspect() provider.Inspection {
	l.inspections.Add(1)
	return provider.Inspection{MaxPlayers: l.maximum}
}

func TestRuntimeReadsNeverInspectProvidersOrConfiguration(t *testing.T) {
	launch := &observationLaunch{maximum: 12}
	manager := observationManager(t, nil, launch)
	manager.refreshRuntimeMetadata()
	if manager.Runtime().MaxPlayers != 12 || launch.inspections.Load() != 1 {
		t.Fatal("metadata refresh did not populate capacity")
	}
	store, lookup := manager.instanceStore, manager.providers
	manager.instanceStore = nil
	manager.providers = func(string) (provider.Services, bool) { panic("Runtime selected a provider") }
	for range 1000 {
		if manager.Runtime().MaxPlayers != 12 {
			t.Fatal("snapshot lost cached capacity")
		}
	}
	manager.instanceStore, manager.providers = store, lookup
	if launch.inspections.Load() != 1 {
		t.Fatal("Runtime performed provider I/O")
	}
	if err := manager.FreshObservation(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestObserverMetadataIsNotInspectedOnEveryRCONPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console := newObservationConsole()
		launch := &observationLaunch{maximum: 12}
		manager := observationManager(t, console, launch)
		if err := manager.StartObserver(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(28 * time.Second)
		synctest.Wait()
		if console.calls.Load() != 15 || launch.inspections.Load() != 1 {
			t.Fatalf("queries=%d inspections=%d before metadata interval", console.calls.Load(), launch.inspections.Load())
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if launch.inspections.Load() != 2 {
			t.Fatal("metadata was not rechecked at30s")
		}
	})
}

func TestObserverAdditionalSubscribersDoNotMultiplyQueries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console := newObservationConsole()
		manager := observationManager(t, console, nil)
		first := manager.SubscribeUpdates()
		defer first.Close()
		if err := manager.StartObserver(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		before := console.calls.Load()
		second := manager.SubscribeUpdates()
		defer second.Close()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if console.calls.Load() != before+1 {
			t.Fatal("second live client multiplied provider queries")
		}
	})
}

func TestObserverRejectsSettingsAndAuthorityChangedDuringQuery(t *testing.T) {
	for _, change := range []string{"disable", "password", "address", "revision", "provider"} {
		t.Run(change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				console := newObservationConsole()
				release := make(chan struct{})
				console.gate = release
				manager := observationManager(t, console, nil)
				done := make(chan error, 1)
				go func() { done <- manager.FreshObservation(context.Background()) }()
				synctest.Wait()
				console.mu.Lock()
				switch change {
				case "disable":
					console.settings.Enabled = false
				case "password":
					console.settings.Password = "new fixture"
				case "address":
					console.settings.Address = "new fixture"
				}
				console.mu.Unlock()
				if change == "revision" || change == "provider" {
					document, state, err := manager.instanceStore.Load()
					if err != nil {
						t.Fatal(err)
					}
					name := "External update"
					document.Definition.Name = &name
					if change == "provider" {
						jar := "server.jar"
						document.Definition.Kind = "generic-java"
						document.Definition.Process = server.Process{Family: server.FamilyJava, Java: &server.JavaProcess{Mode: "jar", Jar: &jar, JVMArgs: []string{}, Args: []string{}}, Stop: server.StopPolicy{Method: "kill"}}
						document.Local.Java = &server.JavaLocalState{Runtime: "auto"}
					}
					if _, _, err := manager.instanceIO.Update(serverconfig.UpdateRequest{Expected: state, Definition: document.Definition, Local: document.Local}); err != nil {
						t.Fatal(err)
					}
				}
				close(release)
				synctest.Wait()
				if err := <-done; !errors.Is(err, errObservationStale) {
					t.Fatalf("obsolete observation result = %v", err)
				}
				if state := manager.Runtime(); state.Status != "offline" || state.RCON.Connected || len(state.Players) != 0 {
					t.Fatalf("old query published into new authority: %+v", state)
				}
			})
		})
	}
}

func TestObserverHeldQueryCannotResurrectAnExitedProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes POSIX cat")
	}
	console := newObservationConsole()
	console.settings.Enabled = false
	manager := observationManager(t, console, nil)
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	console.mu.Lock()
	console.settings.Enabled = true
	console.gate = release
	console.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- manager.FreshObservation(context.Background()) }()
	<-console.entered
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForOffline(t, manager)
	close(release)
	if err := <-done; !errors.Is(err, errObservationStale) {
		t.Fatalf("exited-process query = %v", err)
	}
	if state := manager.Runtime(); state.Status != "offline" || state.PID != 0 || state.RCON.Connected {
		t.Fatalf("old query resurrected process: %+v", state)
	}
}

func TestObserverHeldQueryCannotPublishDuringRestartPreflight(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes POSIX cat")
	}
	console := newObservationConsole()
	console.settings.Enabled = false
	manager := observationManager(t, console, nil)
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	defer finish()
	console.mu.Lock()
	console.settings.Enabled, console.gate = true, release
	console.mu.Unlock()
	query := make(chan error, 1)
	go func() { query <- manager.FreshObservation(context.Background()) }()
	<-console.entered
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForOffline(t, manager)
	settingsRead := make(chan provider.ConsoleSettings, 8)
	console.mu.Lock()
	console.settings.Enabled, console.settingsRead = false, settingsRead
	console.mu.Unlock()
	restart := make(chan error, 1)
	go func() { restart <- manager.Start() }()
	select {
	case <-settingsRead:
	case <-time.After(time.Second):
		t.Fatal("restart did not enter fresh preflight")
	}
	finish()
	if err := <-query; !errors.Is(err, errObservationStale) {
		t.Fatalf("old query survived restart preflight: %v", err)
	}
	if err := <-restart; err != nil {
		t.Fatal(err)
	}
	if state := manager.Runtime(); state.PID == 0 || state.RCON.PlayersKnown || len(state.Players) != 0 {
		t.Fatalf("old query polluted restarted process: %+v", state)
	}
}

type failingObservationInput struct{}

func (failingObservationInput) Write([]byte) (int, error) {
	return 0, errors.New("fixture input failed")
}
func (failingObservationInput) Close() error { return nil }

func TestObserverHeldQueryIsRejectedAfterStopDeliveryRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes POSIX cat")
	}
	console := newObservationConsole()
	console.settings.Enabled = false
	manager := observationManager(t, console, nil)
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	defer finish()
	console.mu.Lock()
	console.settings.Enabled, console.gate = true, release
	console.mu.Unlock()
	query := make(chan error, 1)
	go func() { query <- manager.FreshObservation(context.Background()) }()
	<-console.entered
	// Explicit transport failure fixture; no invalid declaration or external PID.
	manager.mu.Lock()
	input, policy, previousStatus := manager.stdin, manager.stopPolicy, manager.status
	command := "stop"
	manager.stdin, manager.stopPolicy = failingObservationInput{}, server.StopPolicy{Method: "stdin", Command: &command}
	manager.mu.Unlock()
	defer func() { manager.mu.Lock(); manager.stdin, manager.stopPolicy = input, policy; manager.mu.Unlock() }()
	if err := manager.Stop(context.Background()); err == nil {
		t.Fatal("fixture did not exercise Stop rollback")
	}
	finish()
	if err := <-query; !errors.Is(err, errObservationStale) {
		t.Fatalf("old query survived Stop rollback: %v", err)
	}
	if state := manager.Runtime(); state.Status != previousStatus || state.PID == 0 || state.RCON.PlayersKnown {
		t.Fatalf("rollback lost ownership or accepted old query: %+v", state)
	}
}

func TestObserverCommitRejectsKeyRegisteredAfterFinalValidation(t *testing.T) {
	for _, change := range []string{"settings", "revision", "settings-ABA"} {
		t.Run(change, func(t *testing.T) {
			console := newObservationConsole()
			manager := observationManager(t, console, nil)
			old := manager.captureObservation()
			validated := manager.captureObservation()
			if old.token != validated.token {
				t.Fatal("unchanged capture moved the key token")
			}
			if change == "revision" {
				document, state, err := manager.instanceStore.Load()
				if err != nil {
					t.Fatal(err)
				}
				name := "newer authority"
				document.Definition.Name = &name
				if _, _, err := manager.instanceIO.Update(serverconfig.UpdateRequest{Expected: state, Definition: document.Definition, Local: document.Local}); err != nil {
					t.Fatal(err)
				}
			} else {
				console.mu.Lock()
				console.settings.Address = "newer connection"
				console.mu.Unlock()
			}
			latest := manager.captureObservation()
			if change == "settings-ABA" {
				console.mu.Lock()
				console.settings.Address = old.key.settings.Address
				console.mu.Unlock()
				latest = manager.captureObservation()
				if latest.key != old.key {
					t.Fatal("fixture did not recreate the ABA key")
				}
			}
			if latest.token == old.token {
				t.Fatal("newly known key did not advance the commit fence")
			}
			newRoster := provider.ConsoleObservation{Players: []string{"Newer"}, PlayerCount: 1, MaxPlayers: 8}
			status := RCONStatus{Enabled: true, Connected: true, PlayersKnown: true, PlayerCount: 1, MaxPlayers: 8}
			if err := manager.commitConsoleObservation(context.Background(), latest, status, newRoster, nil); err != nil {
				t.Fatal(err)
			}
			manager.commitRuntimeMetadata(latest, 8)
			sub := manager.SubscribeUpdates()
			defer sub.Close()
			// The external validation passed for old; a newer key registered in
			// the gap before the actual locked commit must still reject old.
			if err := manager.commitConsoleObservation(context.Background(), validated, status, provider.ConsoleObservation{Players: []string{"Old"}}, nil); !errors.Is(err, errObservationStale) {
				t.Fatalf("reverse-stale commit = %v", err)
			}
			manager.commitRuntimeMetadata(validated, 12)
			if state := manager.Runtime(); len(state.Players) != 1 || state.Players[0] != "Newer" {
				t.Fatalf("old roster overwrote known newer state: %+v", state)
			}
			if manager.maxPlayers != 8 {
				t.Fatal("old metadata overwrote the new capacity")
			}
			if _, ok := sub.Take(); ok {
				t.Fatal("rejected old commits still published invalidation")
			}
		})
	}
}

func TestObserverShutdownCancelsOnlyItsOwnerQuery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console := newObservationConsole()
		console.gate = make(chan struct{})
		manager := observationManager(t, console, nil)
		done := make(chan error, 1)
		go func() { done <- manager.FreshObservation(context.Background()) }()
		synctest.Wait()
		if err := manager.StopObserver(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled owner = %v", err)
		}
		if console.active.Load() != 0 || console.closed.Load() != 0 {
			t.Fatal("shutdown left a query active or closed the shared Console")
		}
		if err := manager.FreshObservation(context.Background()); !errors.Is(err, errObserverClosed) {
			t.Fatalf("closed observer accepted work: %v", err)
		}
	})
}

func TestObserverLateCommandRosterCannotOverwriteStoppedOrChangedState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes POSIX cat")
	}
	for _, change := range []string{"stop", "restart", "settings"} {
		t.Run(change, func(t *testing.T) {
			console := newObservationConsole()
			console.settings.Enabled = false
			manager := observationManager(t, console, &launchGuard{})
			if err := manager.Start(); err != nil {
				t.Fatal(err)
			}
			release := make(chan struct{})
			var releaseOnce sync.Once
			finish := func() { releaseOnce.Do(func() { close(release) }) }
			defer finish()
			console.mu.Lock()
			console.settings.Enabled = true
			console.executeGate = release
			console.mu.Unlock()
			done := make(chan error, 1)
			go func() { done <- manager.SendCommand(context.Background(), "list") }()
			select {
			case <-console.executeEntered:
			case <-time.After(time.Second):
				t.Fatal("command did not reach Execute")
			}
			if change == "settings" {
				console.mu.Lock()
				console.settings.Address = "new connection"
				console.mu.Unlock()
				manager.captureObservation()
			} else {
				if err := manager.Stop(context.Background()); err != nil {
					t.Fatal(err)
				}
				waitForOffline(t, manager)
				if console.closed.Load() != 0 {
					t.Fatal("process exit closed a shared service")
				}
				if change == "restart" {
					console.mu.Lock()
					console.settings.Enabled = false
					console.mu.Unlock()
					if err := manager.Start(); err != nil {
						t.Fatal(err)
					}
				}
			}
			finish()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if state := manager.Runtime(); state.RCON.PlayersKnown || len(state.Players) != 0 {
				t.Fatalf("late command polluted newer runtime: %+v", state)
			}
		})
	}
}
