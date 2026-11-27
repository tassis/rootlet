package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

func TestUpdatesReconcileFailedMutationAgainstActualPersistedRevision(t *testing.T) {
	root := t.TempDir()
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"fixture-command\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"}); err != nil {
		t.Fatal(err)
	}
	sub := manager.SubscribeUpdates()
	defer sub.Close()
	document, before, err := manager.instanceStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	name := "committed before simulated sync failure"
	document.Definition.Name = &name
	if _, err := manager.instanceStore.Save(document, before); err != nil {
		t.Fatal(err)
	}
	// Exact error-boundary seam: perform a real write, then report the error a
	// post-replace directory sync could return. No injected production FS hooks.
	manager.invalidateFailedConfigurationMutation(before, errors.New("fixture sync failed after replace"))
	if notice, ok := sub.Take(); !ok || !slices.Equal(notice.Domains, []string{"instance"}) {
		t.Fatal("changed authority was lost behind a persistence error")
	}
	_, current, err := manager.instanceStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	manager.invalidateFailedConfigurationMutation(current, serverstate.ErrConflict)
	if _, ok := sub.Take(); ok {
		t.Fatal("unchanged CAS rejection generated a mutation event")
	}
	if err := os.Remove(manager.instanceStore.Path()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(manager.instanceStore.Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	manager.invalidateFailedConfigurationMutation(current, serverstate.ErrConflict)
	if _, ok := sub.Take(); ok {
		t.Fatal("definite conflict was reclassified as a committed write")
	}
	manager.invalidateFailedConfigurationMutation(current, errors.New("fixture write outcome unknown"))
	if _, ok := sub.Take(); !ok {
		t.Fatal("unknown outcome with unreadable authority did not request a resync")
	}
}

type exportMutationCodec struct {
	server.KindCodec
	calls   atomic.Int32
	entered chan struct{}
	release <-chan struct{}
}

func (c *exportMutationCodec) EncodePortable(definition server.DefinitionSnapshot) ([]byte, error) {
	if c.calls.Add(1) == 3 {
		c.entered <- struct{}{}
		<-c.release
		return nil, errors.New("fixture export projection failed after replacement")
	}
	return c.KindCodec.EncodePortable(definition)
}

func TestUpdatesExportNotifiesBeforeFollowupPreviewFailure(t *testing.T) {
	root := t.TempDir()
	release := make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	defer finish()
	base, _ := server.GenericCodecs("generic-server")
	codec := &exportMutationCodec{KindCodec: base, entered: make(chan struct{}, 1), release: release}
	store, err := serverstate.New(root, func(kind string) (server.KindCodec, bool) { return codec, kind == "generic-server" })
	if err != nil {
		t.Fatal(err)
	}
	manager, err := New(root, Dependencies{Store: store, Configuration: serverconfig.NewService(store)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"fixture-command\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"}); err != nil {
		t.Fatal(err)
	}
	sub := manager.SubscribeUpdates()
	defer sub.Close()
	preview, err := manager.PreviewInstanceExport()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("export preview emitted a mutation event")
	}
	request := serverstate.ExportOverwriteRequest{ExpectedLocal: preview.LocalState, ExpectedDestination: preview.DestinationState}
	if _, err := manager.OverwriteInstanceExport(request); !errors.Is(err, serverstate.ErrExportConfirmation) {
		t.Fatalf("unconfirmed export = %v", err)
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("missing overwrite confirmation generated an event")
	}
	request.ConfirmOverwrite = true
	stale := request
	stale.ExpectedLocal.Revision = strings.Repeat("b", 64)
	if _, err := manager.OverwriteInstanceExport(stale); !errors.Is(err, serverstate.ErrConflict) {
		t.Fatalf("stale export = %v", err)
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("stale export generated a mutation event")
	}
	done := make(chan error, 1)
	go func() { _, err := manager.OverwriteInstanceExport(request); done <- err }()
	select {
	case <-codec.entered:
	case err := <-done:
		t.Fatalf("export ended before post-write preview: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("export did not reach post-write preview")
	}
	if notice, ok := sub.Take(); !ok || !slices.Equal(notice.Domains, []string{"instance"}) {
		t.Fatal("manifest replacement was hidden behind preview failure")
	}
	content, err := os.ReadFile(filepath.Join(root, "instance.toml"))
	if err != nil || string(content) != preview.Content {
		t.Fatal("export did not actually replace the owned manifest")
	}
	finish()
	if err := <-done; err == nil {
		t.Fatal("failed follow-up preview was reported as success")
	}
}

func TestUpdatesPreparationPublishesDurableIdentityAndCompletionOnExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes a POSIX setup hook")
	}
	for _, outcome := range []string{"success", "failure"} {
		t.Run(outcome, func(t *testing.T) {
			root := t.TempDir()
			exit := "0"
			if outcome == "failure" {
				exit = "1"
			}
			mustWrite(t, filepath.Join(root, "setup.sh"), "#!/bin/sh\nexit "+exit+"\n")
			manager, err := NewManager(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"hook\"\nunix=\"setup.sh\"\nargs=[]\ntimeout_seconds=30\n[process.exec]\ncommand=\"fixture-command\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"}); err != nil {
				t.Fatal(err)
			}
			sub := manager.SubscribeUpdates()
			defer sub.Close()
			err = manager.Prepare()
			if (err == nil) != (outcome == "success") {
				t.Fatalf("prepare result=%v outcome=%s", err, outcome)
			}
			if notice, ok := sub.Take(); !ok || !slices.Contains(notice.Domains, "instance") {
				t.Fatal("preparation exit did not invalidate durable setup state")
			}
			current, err := manager.Configuration()
			if err != nil || !current.IdentityLocked {
				t.Fatal("preparation identity lock was not persisted")
			}
			completed := current.Local.Setup.Hook.CompletedFingerprint != nil
			if completed != (outcome == "success") {
				t.Fatal("setup completion did not match the notified persisted state")
			}
			if manager.Runtime().Status != "offline" || manager.Runtime().PID != 0 {
				t.Fatal("Prepare unexpectedly started a server")
			}
		})
	}
}

func TestUpdatesFailedUnexecutedLaunchPublishesAfterIdentityRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX executable-format failure")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "invalid-executable"), []byte("not a valid executable format\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.BootstrapInstance(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"bin/invalid-executable\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"}); err != nil {
		t.Fatal(err)
	}
	before, err := manager.Configuration()
	if err != nil {
		t.Fatal(err)
	}
	sub := manager.SubscribeUpdates()
	defer sub.Close()
	if err := manager.Start(); err == nil {
		t.Fatal("invalid executable unexpectedly started")
	}
	if notice, ok := sub.Take(); !ok || !slices.Contains(notice.Domains, "instance") {
		t.Fatal("failed launch omitted final authority invalidation")
	}
	after, err := manager.Configuration()
	if err != nil || after.IdentityLocked || *before.Revision != *after.Revision {
		t.Fatal("definite unexecuted failure did not restore the original authority")
	}
	if manager.Runtime().PID != 0 || manager.Runtime().Status != "offline" {
		t.Fatal("failed fixture launch retained ownership")
	}
}
