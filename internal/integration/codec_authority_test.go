package integration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

func TestCodecBackedAuthorityPreservesIdentityAndRejectsTamperedState(t *testing.T) {
	root := t.TempDir()
	source := `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft-java]
version="1.21.1"
platform="vanilla"
[process.java]
jvm_args=[]
args=["nogui"]
`
	if err := os.WriteFile(filepath.Join(root, "instance.toml"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := serverstate.New(root, integrationCodecs)
	if err != nil {
		t.Fatal(err)
	}
	service := serverconfig.NewService(store)
	initial, err := service.Bootstrap(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceRoot})
	if err != nil {
		t.Fatal(err)
	}
	initial.Document, initial.State, err = service.LockIdentity(initial.State)
	if err != nil {
		t.Fatal(err)
	}
	definition := initial.Document.Definition
	name, heap := "Renamed", "6G"
	definition.Name = &name
	definition.Process.Java.MaximumHeap = &heap
	definition.Process.Java.Args = []string{"nogui", "--example"}
	updated, revision, err := service.Update(serverconfig.UpdateRequest{Expected: initial.State, Definition: definition, Local: initial.Document.Local})
	if err != nil || updated.Definition.Name == nil || *updated.Definition.Process.Java.MaximumHeap != "6G" {
		t.Fatalf("runtime update = %#v, %v", updated, err)
	}
	invalid := updated.Definition
	javaCopy := *invalid.Process.Java
	initialHeap, maximumHeap := "8G", "1G"
	javaCopy.InitialHeap, javaCopy.MaximumHeap = &initialHeap, &maximumHeap
	invalid.Process.Java = &javaCopy
	if _, _, err := service.Update(serverconfig.UpdateRequest{Expected: revision, Definition: invalid, Local: updated.Local}); err == nil {
		t.Fatal("invalid heap relationship was accepted")
	}
	if _, current, err := store.Load(); err != nil || current != revision {
		t.Fatalf("invalid runtime edit changed authority: %#v, %v", current, err)
	}
	definition = updated.Definition
	definition.Kind = "generic-server"
	definition.Config = json.RawMessage(`{}`)
	if _, _, err := service.Update(serverconfig.UpdateRequest{Expected: revision, Definition: definition, Local: updated.Local}); !errors.Is(err, server.ErrIdentityImmutable) {
		t.Fatalf("submitted kind selected another mutation policy: %v", err)
	}
	definition = updated.Definition
	definition.Config = gameConfig("1.21.1", "fabric", stringPointerIfSet("0.16.9"))
	if _, _, err := service.Update(serverconfig.UpdateRequest{Expected: revision, Definition: definition, Local: updated.Local}); !errors.Is(err, server.ErrIdentityImmutable) {
		t.Fatalf("platform update = %v", err)
	}
	if _, err := service.Bootstrap(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceRoot}); !errors.Is(err, serverstate.ErrAlreadyInitialized) {
		t.Fatalf("second bootstrap = %v", err)
	}
	data, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]json.RawMessage
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if string(saved["formatVersion"]) != "2" {
		t.Fatal("format version unexpectedly changed")
	}
	var local map[string]json.RawMessage
	if err := json.Unmarshal(saved["local"], &local); err != nil {
		t.Fatal(err)
	}
	local["providerState"] = json.RawMessage(`{"forgedCompletion":true}`)
	saved["local"], _ = json.Marshal(local)
	tampered, _ := json.Marshal(saved)
	if err := os.WriteFile(store.Path(), tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.EnsureAdopted(); err == nil {
		t.Fatal("forged private state was accepted")
	}
	if _, err := service.Bootstrap(serverstate.BootstrapRequest{Source: serverstate.BootstrapSourceRoot}); err == nil {
		t.Fatal("invalid local authority fell back to a valid portable declaration")
	}
	after, _ := os.ReadFile(store.Path())
	if string(after) != string(tampered) {
		t.Fatal("invalid local authority was rewritten")
	}
}
