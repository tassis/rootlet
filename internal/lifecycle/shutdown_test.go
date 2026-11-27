package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/server"
)

func shutdownFixture(t *testing.T, script, method string) (*Manager, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("owned fixture executes POSIX shell")
	}
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "fixture.sh"), script)
	definition := localExecDefinition("sh", "quit")
	definition.Process.Exec.Args = []string{"fixture.sh"}
	if method == "kill" {
		definition.Process.Stop = server.StopPolicy{Method: "kill"}
	} else {
		definition.Process.Stop.Method = method
		definition.Process.Stop.TimeoutSeconds = intPointer(3)
		if method != "stdin" {
			definition.Process.Stop.Command = nil
		}
	}
	saveLocalDefinition(t, root, definition, server.LocalState{})
	m, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		m.mu.Lock()
		cmd, completion := m.cmd, m.processCompletion
		m.mu.Unlock()
		if cmd != nil {
			_ = cmd.Signal(true)
		}
		if completion != nil {
			select {
			case <-completion.done:
			case <-time.After(3 * time.Second):
				t.Error("owned fixture did not reap")
			}
		}
		m.CloseUpdates()
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	waitShutdownFile(t, root, "ready")
	return m, root
}

type shutdownConsole struct {
	*observationConsole
	stops   atomic.Int32
	request func(context.Context) error
}

func (c *shutdownConsole) RequestStop(ctx context.Context, _ provider.ConsoleSettings) error {
	c.stops.Add(1)
	return c.request(ctx)
}

func TestShutdownRCONStopAndFallbackKeepConsoleOpen(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprint(fallback), func(t *testing.T) {
			m, root := shutdownFixture(t, "touch ready; IFS= read -r line; [ \"$line\" = quit ] || exit 1; touch stopping; while [ ! -f release ]; do sleep 0.01; done; exit 0\n", "stdin")
			m.mu.Lock()
			input := m.stdin
			m.mu.Unlock()
			console := &shutdownConsole{observationConsole: newObservationConsole(), request: func(context.Context) error {
				if fallback {
					return errors.New("fixture RCON unavailable")
				}
				_, err := io.WriteString(input, "quit\n")
				return err
			}}
			m.mu.Lock()
			m.game.Console = console
			m.gameActive = true
			m.mu.Unlock()
			done := make(chan error, 1)
			go func() { done <- m.Shutdown(context.Background()) }()
			waitShutdownFile(t, root, "stopping")
			if console.closed.Load() != 0 {
				t.Fatal("stop closed Console before game exited")
			}
			mustWrite(t, filepath.Join(root, "release"), "")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if console.stops.Load() != 1 || console.closed.Load() != 0 {
				t.Fatal("RCON stop repeated or Console prematurely closed")
			}
		})
	}
}

func TestShutdownCancelsBlockedRCONBeforeReturning(t *testing.T) {
	m, _ := shutdownFixture(t, "touch ready; sleep 300\n", "stdin")
	returned := make(chan struct{})
	console := &shutdownConsole{observationConsole: newObservationConsole(), request: func(ctx context.Context) error { <-ctx.Done(); close(returned); return ctx.Err() }}
	m.mu.Lock()
	m.game.Console = console
	m.gameActive = true
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := m.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrShutdownIncomplete) {
		t.Fatalf("RCON cancellation=%v", err)
	}
	select {
	case <-returned:
	default:
		t.Fatal("RCON stop callback remains active")
	}
	if console.closed.Load() != 0 {
		t.Fatal("Manager closed shared Console")
	}
}

func TestShutdownNaturalExitBetweenCaptureAndDispatch(t *testing.T) {
	m, root := shutdownFixture(t, "touch ready; while [ ! -f exit-now ]; do sleep 0.01; done; exit 0\n", "terminate")
	m.mu.Lock()
	cmd, completion := m.cmd, m.processCompletion
	m.mu.Unlock()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	defer finish()
	done := make(chan error, 1)
	go func() {
		done <- m.shutdown(context.Background(), func(force bool) error {
			if force {
				t.Error("natural exit was forced")
			}
			close(entered)
			<-release
			return cmd.Signal(force)
		})
	}()
	<-entered
	mustWrite(t, filepath.Join(root, "exit-now"), "")
	select {
	case <-completion.done:
	case <-time.After(time.Second):
		t.Fatal("natural fixture did not exit")
	}
	finish()
	if err := <-done; err != nil {
		t.Fatalf("natural capture/dispatch race=%v", err)
	}
}

func TestShutdownRacesOrdinaryStopWithoutDuplicateDispatch(t *testing.T) {
	m, root := shutdownFixture(t, "touch ready; while IFS= read -r line; do echo \"$line\" >> commands; touch stopping; while [ ! -f release ]; do sleep 0.01; done; exit 0; done\n", "stdin")
	start := make(chan struct{})
	stopped, shutdown := make(chan error, 1), make(chan error, 1)
	go func() { <-start; stopped <- m.Stop(context.Background()) }()
	go func() { <-start; shutdown <- m.Shutdown(context.Background()) }()
	close(start)
	waitShutdownFile(t, root, "stopping")
	stopErr := <-stopped
	mustWrite(t, filepath.Join(root, "release"), "")
	if err := <-shutdown; err != nil {
		t.Fatal(err)
	}
	if stopErr != nil && !errors.Is(stopErr, ErrOperationInProgress) {
		t.Fatalf("concurrent Stop=%v", stopErr)
	}
	data, err := os.ReadFile(filepath.Join(root, "commands"))
	if err != nil || string(data) != "quit\n" {
		t.Fatalf("duplicate stop=%q %v", data, err)
	}
}

func TestShutdownFailedTerminateForcesWithoutWaitingFullGrace(t *testing.T) {
	m, _ := shutdownFixture(t, "touch ready; sleep 300\n", "terminate")
	m.mu.Lock()
	cmd := m.cmd
	m.mu.Unlock()
	failure := errors.New("fixture graceful signal rejected")
	started := time.Now()
	err := m.shutdown(context.Background(), func(force bool) error {
		if !force {
			return failure
		}
		if m.Runtime().Status != "stopping" {
			t.Error("failed shutdown dispatch rolled runtime back")
		}
		if err := m.SendCommand(context.Background(), "must-not-write"); err == nil {
			t.Error("shutdown accepted commands while escalating")
		}
		return cmd.Signal(true)
	})
	if !errors.Is(err, failure) || errors.Is(err, ErrShutdownIncomplete) || m.Runtime().PID != 0 || time.Since(started) > time.Second {
		t.Fatalf("failed terminate=%v elapsed=%s", err, time.Since(started))
	}
}

type shutdownInput struct {
	io.WriteCloser
	closed chan struct{}
	once   sync.Once
}

func (i *shutdownInput) Close() error {
	err := i.WriteCloser.Close()
	i.once.Do(func() { close(i.closed) })
	return err
}

func TestShutdownClosesInputBeforeForceOwnershipSignal(t *testing.T) {
	m, _ := shutdownFixture(t, "touch ready; sleep 300\n", "stdin")
	m.mu.Lock()
	cmd := m.cmd
	input := &shutdownInput{WriteCloser: m.stdin, closed: make(chan struct{})}
	m.stdin = input
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- m.shutdown(ctx, func(force bool) error {
			select {
			case <-input.closed:
			default:
				t.Error("force signal ran before captured stdin close")
			}
			return cmd.Signal(force)
		})
	}()
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrShutdownIncomplete) {
		t.Fatalf("force ordering=%v", err)
	}
}

func waitShutdownFile(t *testing.T, root, name string) {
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

func TestShutdownGracefulPoliciesWaitForActualExit(t *testing.T) {
	for _, method := range []string{"stdin", "terminate"} {
		t.Run(method, func(t *testing.T) {
			script := "finish() { touch stopping; while [ ! -f release ]; do sleep 0.01; done; touch stopped; exit 0; };\n"
			if method == "stdin" {
				script += "touch ready; while IFS= read -r line; do [ \"$line\" = quit ] && finish; done\n"
			} else {
				script += "trap finish TERM; touch ready; while :; do sleep 1; done\n"
			}
			m, root := shutdownFixture(t, script, method)
			done := make(chan error, 1)
			go func() { done <- m.Shutdown(context.Background()) }()
			waitShutdownFile(t, root, "stopping")
			select {
			case err := <-done:
				t.Fatalf("Shutdown returned before game finished: %v", err)
			default:
			}
			if m.Runtime().PID == 0 {
				t.Fatal("runtime cleared PID before exit")
			}
			mustWrite(t, filepath.Join(root, "release"), "")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			waitShutdownFile(t, root, "stopped")
			if m.Runtime().PID != 0 {
				t.Fatal("Shutdown returned before reap")
			}
			if err := m.Shutdown(context.Background()); err != nil {
				t.Fatalf("repeat Shutdown=%v", err)
			}
		})
	}
}

func TestShutdownPolicyDeadlineForcesAndReaps(t *testing.T) {
	m, _ := shutdownFixture(t, "touch ready; while IFS= read -r line; do :; done\n", "stdin")
	m.mu.Lock()
	m.stopPolicy.TimeoutSeconds = intPointer(1)
	m.mu.Unlock()
	started := time.Now()
	err := m.Shutdown(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrShutdownIncomplete) || m.Runtime().PID != 0 {
		t.Fatalf("forced shutdown=%v runtime=%+v", err, m.Runtime())
	}
	if elapsed := time.Since(started); elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("policy grace elapsed=%s", elapsed)
	}
}

func TestShutdownCancellationUnblocksUnreadStdin(t *testing.T) {
	m, _ := shutdownFixture(t, "touch ready; sleep 300\n", "stdin")
	command := strings.Repeat("x", 1<<20)
	m.mu.Lock()
	m.stopPolicy.Command = &command
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := m.Shutdown(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrShutdownIncomplete) || m.Runtime().PID != 0 || time.Since(started) > time.Second {
		t.Fatalf("blocked stdin shutdown=%v elapsed=%s", err, time.Since(started))
	}
}

func TestShutdownFailedForceStillUnblocksStdinAndReportsIncomplete(t *testing.T) {
	m, _ := shutdownFixture(t, "touch ready; sleep 300\n", "stdin")
	command := strings.Repeat("x", 1<<20)
	m.mu.Lock()
	m.stopPolicy.Command = &command
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	failure := errors.New("fixture force delivery failed")
	started := time.Now()
	err := m.shutdown(ctx, func(bool) error { return failure })
	if !errors.Is(err, failure) || !errors.Is(err, ErrShutdownIncomplete) || time.Since(started) > 6*time.Second {
		t.Fatalf("force failure=%v elapsed=%s", err, time.Since(started))
	}
	if m.Runtime().Status != "stopping" {
		t.Fatal("incomplete forced recovery no longer reports stopping")
	}
}

func TestShutdownJoinsExistingStopWithoutRepeatingCommand(t *testing.T) {
	m, root := shutdownFixture(t, "touch ready; IFS= read -r first; echo \"$first\" > command; touch stopping; while [ ! -f release ]; do sleep 0.01; done; exit 0\n", "stdin")
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitShutdownFile(t, root, "stopping")
	m.mu.Lock()
	deadline := m.stopDeadline
	m.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- m.Shutdown(context.Background()) }()
	mustWrite(t, filepath.Join(root, "release"), "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "command"))
	if err != nil || string(data) != "quit\n" {
		t.Fatalf("stop command=%q %v", data, err)
	}
	if deadline.IsZero() {
		t.Fatal("existing Stop had no deadline")
	}
}

func TestShutdownNoOwnerDoesNotStopExternalRCON(t *testing.T) {
	console := newObservationConsole()
	m := observationManager(t, console, nil)
	if err := m.FreshObservation(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !m.Runtime().RCON.Connected || m.Runtime().PID != 0 {
		t.Fatal("fixture is not external RCON-only")
	}
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if console.closed.Load() != 0 || !m.Runtime().RCON.Connected {
		t.Fatal("Shutdown changed an external server")
	}
}

func TestShutdownJoinsCompletionAfterPIDWasCleared(t *testing.T) {
	m, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.processCompletion = &processCompletion{done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Shutdown(ctx); !errors.Is(err, ErrShutdownIncomplete) {
		t.Fatalf("unjoined completion=%v", err)
	}
	close(m.processCompletion.done)
	if err := m.Shutdown(ctx); err != nil {
		t.Fatalf("completed no-PID shutdown=%v", err)
	}
}
