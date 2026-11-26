package managed

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/serverconfig"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

type fakeLocker struct {
	locked *Artifact
	state  instanceconfig.State
}

func (l *fakeLocker) LockProviderArtifact(expected instanceconfig.State, candidate Artifact) (Artifact, instanceconfig.State, bool, error) {
	if l.locked != nil {
		if !SameArtifact(*l.locked, candidate) {
			return *l.locked, l.state, true, serverconfig.ErrProviderArtifactConflict
		}
		return *l.locked, l.state, true, nil
	}
	l.locked = &candidate
	l.state = instanceconfig.State{Exists: true, Revision: strings.Repeat("b", 64)}
	return candidate, l.state, false, nil
}

func TestAcquireLocksFinalURLCachesAndRetrySkipsMutableResolver(t *testing.T) {
	data := []byte("artifact")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	hosts := map[string]struct{}{"allowed.test": {}}
	requests := 0
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests++
		if request.URL.Path == "/start" {
			return redirect("https://allowed.test/final"), nil
		}
		if request.Method == http.MethodHead {
			return response(http.StatusOK, "application/octet-stream", ""), nil
		}
		return response(http.StatusOK, "application/octet-stream", string(data)), nil
	})
	httpClient := newHTTP(transport, hosts, time.Second, time.Second)
	cache, _ := NewCache(t.TempDir())
	locker := &fakeLocker{}
	acquirer := &Acquirer{HTTP: httpClient, Cache: cache, Lock: locker}
	resolverCalls := 0
	resolver := func(context.Context) (Artifact, error) {
		resolverCalls++
		return Artifact{ID: "test", URL: "https://allowed.test/start", Integrity: Integrity{Algorithm: IntegritySHA256, Value: digest}}, nil
	}
	first, err := acquirer.Acquire(context.Background(), instanceconfig.State{Exists: true, Revision: strings.Repeat("a", 64)}, nil, resolver)
	if err != nil {
		t.Fatal(err)
	}
	if first.Artifact.URL != "https://allowed.test/final" || resolverCalls != 1 || first.LockReused || first.CacheReused {
		t.Fatalf("first acquisition = %#v, resolver calls %d", first, resolverCalls)
	}
	second, err := acquirer.Acquire(context.Background(), first.State, &first.Artifact, func(context.Context) (Artifact, error) {
		t.Fatal("retry called mutable resolver")
		return Artifact{}, nil
	})
	if err != nil || !second.LockReused || !second.CacheReused || requests != 3 {
		t.Fatalf("retry acquisition = %#v, %v, requests %d", second, err, requests)
	}
	content, err := io.ReadAll(strings.NewReader(string(data)))
	if err != nil || string(content) != "artifact" {
		t.Fatal(err)
	}
}

func TestAcquireReturnsTypedConflictForMetadataDrift(t *testing.T) {
	locked := Artifact{ID: "locked", URL: "https://allowed.test/final", Integrity: Integrity{Algorithm: IntegritySHA256, Value: strings.Repeat("a", 64)}}
	locker := &fakeLocker{locked: &locked, state: instanceconfig.State{Exists: true, Revision: strings.Repeat("b", 64)}}
	httpClient := newHTTP(roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return response(http.StatusOK, "application/octet-stream", ""), nil
	}), map[string]struct{}{"allowed.test": {}}, time.Second, time.Second)
	cache, _ := NewCache(t.TempDir())
	acquirer := &Acquirer{HTTP: httpClient, Cache: cache, Lock: locker}
	candidate := locked
	candidate.ID = "changed"
	_, err := acquirer.Acquire(context.Background(), locker.state, nil, func(context.Context) (Artifact, error) { return candidate, nil })
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("Acquire() error = %v", err)
	}
}

func TestAcquireCancellationKeepsLockAndRetryUsesIt(t *testing.T) {
	data := []byte("artifact")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	entered := make(chan struct{}, 1)
	var retry atomic.Bool
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodHead {
			return response(http.StatusOK, "application/octet-stream", ""), nil
		}
		if !retry.Load() {
			entered <- struct{}{}
			<-request.Context().Done()
			return nil, request.Context().Err()
		}
		return response(http.StatusOK, "application/octet-stream", string(data)), nil
	})
	cache, _ := NewCache(t.TempDir())
	locker := &fakeLocker{}
	acquirer := &Acquirer{HTTP: newHTTP(transport, map[string]struct{}{"allowed.test": {}}, time.Second, time.Second), Cache: cache, Lock: locker}
	state := instanceconfig.State{Exists: true, Revision: strings.Repeat("a", 64)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := acquirer.Acquire(ctx, state, nil, func(context.Context) (Artifact, error) {
			return Artifact{ID: "test", URL: "https://allowed.test/final", Integrity: Integrity{Algorithm: IntegritySHA256, Value: digest}}, nil
		})
		done <- err
	}()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Acquire() error = %v", err)
	}
	if locker.locked == nil {
		t.Fatal("cancelled acquisition did not persist its artifact lock")
	}
	retry.Store(true)
	result, err := acquirer.Acquire(context.Background(), locker.state, locker.locked, func(context.Context) (Artifact, error) {
		t.Fatal("retry called mutable resolver")
		return Artifact{}, nil
	})
	if err != nil || !result.LockReused {
		t.Fatalf("retry acquisition = %#v, %v", result, err)
	}
}
