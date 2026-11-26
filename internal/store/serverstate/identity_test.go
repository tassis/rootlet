package serverstate

import (
	"errors"
	"testing"

	"github.com/tassis/rootlet/internal/server"
)

func TestUsedIdentityCannotBeClearedOrReplacedThroughNormalWrites(t *testing.T) {
	store := mustNewStore(t, t.TempDir())
	document := validExecDocument()
	initial, err := store.Save(document, State{})
	if err != nil {
		t.Fatal(err)
	}
	portable := NewPortable(store)
	locked, state, err := portable.LockIdentity(initial)
	if err != nil {
		t.Fatal(err)
	}
	locked.Local.IdentityLocked = false
	if _, err := store.Save(locked, state); !errors.Is(err, server.ErrIdentityImmutable) {
		t.Fatalf("normal save unlocked identity: %v", err)
	}
	if _, _, err := portable.UpdateDraft(document.Definition, state, ""); !errors.Is(err, server.ErrIdentityImmutable) {
		t.Fatalf("draft transaction unlocked identity: %v", err)
	}
	used, _, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	used.Definition.Process.Exec.Command = "another-server"
	if _, err := store.Save(used, state); !errors.Is(err, server.ErrIdentityImmutable) {
		t.Fatalf("used target changed: %v", err)
	}
	if _, after, err := store.Load(); err != nil || after != state {
		t.Fatalf("rejected writes changed authority: %#v/%v", after, err)
	}
}

func TestFailedLaunchReservationCannotUndoAConcurrentWrite(t *testing.T) {
	store := mustNewStore(t, t.TempDir())
	initial, err := store.Save(validExecDocument(), State{})
	if err != nil {
		t.Fatal(err)
	}
	portable := NewPortable(store)
	reservation, err := portable.ReserveLaunch(initial)
	if err != nil {
		t.Fatal(err)
	}
	document, state, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	name := "Concurrent operational edit"
	document.Definition.Name = &name
	next, err := store.Save(document, state)
	if err != nil {
		t.Fatal(err)
	}
	if err := reservation.CancelUnexecuted(); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale reservation rolled back: %v", err)
	}
	after, final, err := store.Load()
	if err != nil || final != next || !after.Local.IdentityInUse() || *after.Definition.Name != name {
		t.Fatalf("rollback erased newer authority: %#v/%v", after, err)
	}
}
