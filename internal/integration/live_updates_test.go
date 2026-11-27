package integration

import (
	"slices"
	"testing"

	"github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

func TestLiveUpdatesConfigurationCommitAndRejectedWrites(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := manager.SubscribeUpdates()
	defer sub.Close()
	request := serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceUpload, Content: "schema_version=1\nkind=\"generic-server\"\n[setup]\nmode=\"external\"\n[process.exec]\ncommand=\"fixture-command\"\nargs=[]\n[process.stop]\nmethod=\"kill\"\n"}
	confirmation, err := manager.BootstrapInstance(request)
	if err != nil {
		t.Fatal(err)
	}
	if notice, ok := sub.Take(); !ok || !slices.Contains(notice.Domains, "instance") {
		t.Fatalf("bootstrap commit did not invalidate instance: %+v, %v", notice, ok)
	}
	configuration := confirmation.Configuration
	name := "committed name"
	definition := *configuration.Definition
	definition.Name = &name
	update := lifecycle.ConfigurationUpdate{ExpectedExists: true, Revision: configuration.Revision, Definition: definition, Local: lifecycle.RuntimeConfiguration{Java: configuration.Local.Java, Setup: configuration.Local.Setup}}
	saved, err := manager.UpdateConfiguration(update)
	if err != nil {
		t.Fatal(err)
	}
	if notice, ok := sub.Take(); !ok || !slices.Contains(notice.Domains, "instance") {
		t.Fatalf("ordinary config commit did not invalidate instance: %+v, %v", notice, ok)
	}
	if _, err := manager.UpdateConfiguration(update); err == nil {
		t.Fatal("stale revision was accepted")
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("stale CAS failure generated a mutation notification")
	}
	if _, err := manager.BootstrapInstance(request); err == nil {
		t.Fatal("duplicate bootstrap was accepted")
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("rejected duplicate bootstrap generated a mutation notification")
	}
	for range 5 {
		_ = manager.Instance()
		if _, err := manager.Configuration(); err != nil {
			t.Fatal(err)
		}
		_ = manager.Runtime()
		_ = manager.LogSnapshot()
		if _, ok := sub.Take(); ok {
			t.Fatal("reading snapshots created an invalidation loop")
		}
	}
	current, err := manager.Configuration()
	if err != nil || current.Revision == nil || *current.Revision != *saved.Revision || *current.Definition.Name != name {
		t.Fatal("read-only checks changed persisted authority")
	}
}
