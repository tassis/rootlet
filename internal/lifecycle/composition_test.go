package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/process"
	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

type launchGuard struct {
	calls   int
	failure error
	cancel  context.CancelFunc
	cleaned *bool
}

func (g *launchGuard) CheckStart() error                                            { g.calls++; return g.failure }
func (g *launchGuard) Inspect() provider.Inspection                                 { return provider.Inspection{MaxPlayers: 20} }
func (g *launchGuard) JavaMajor(server.Definition, server.LocalState) (*int, error) { return nil, nil }
func (g *launchGuard) Stage(_ context.Context, request provider.StageRequest) (provider.StageResult, error) {
	result := provider.StageResult{Spec: request.Spec}
	if g.cancel != nil {
		g.cancel()
		result.Handled = true
		result.Inputs = []process.StagedInput{{Cleanup: func() error { *g.cleaned = true; return nil }}}
	}
	return result, nil
}

func TestLifecycleComposesWithoutJavaOrConcreteGame(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX executable")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "bin", "service")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nwhile :; do sleep 1; done\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := serverstate.New(root)
	if err != nil {
		t.Fatal(err)
	}
	configuration := serverconfig.NewService(store)
	_, err = configuration.Bootstrap(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"bin/service\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := New(root, Dependencies{Store: store, Configuration: configuration})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.StartContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if manager.Runtime().PID == 0 {
		t.Fatal("generic process was not owned")
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for manager.Runtime().Status != "offline" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if manager.Runtime().Status != "offline" {
		t.Fatal("generic process was not reaped")
	}
	failure := errors.New("game launch denied")
	guard := &launchGuard{failure: failure}
	guarded, err := New(root, Dependencies{Store: store, Configuration: configuration, Game: provider.Services{Kind: "generic-server", Launch: guard}})
	if err != nil {
		t.Fatal(err)
	}
	if err := guarded.StartContext(context.Background()); !errors.Is(err, failure) || guard.calls != 1 || guarded.Runtime().PID != 0 {
		t.Fatalf("launch guard = %v, calls=%d", err, guard.calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cleaned := false
	guard.failure, guard.cancel, guard.cleaned = nil, cancel, &cleaned
	if err := guarded.StartContext(ctx); !errors.Is(err, context.Canceled) || guarded.Runtime().PID != 0 || !cleaned {
		t.Fatalf("cancel during final staging = %v, PID=%d, cleaned=%v", err, guarded.Runtime().PID, cleaned)
	}
}
