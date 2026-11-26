package managed

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type fakeFetcher struct {
	data    []byte
	calls   atomic.Int32
	gate    chan struct{}
	started chan struct{}
}

func (f *fakeFetcher) FetchArtifact(ctx context.Context, _ Artifact, destination io.Writer) error {
	f.calls.Add(1)
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.gate != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-f.gate:
		}
	}
	_, err := destination.Write(f.data)
	return err
}

func TestCacheIntegrityReuseCorruptionAndPermissions(t *testing.T) {
	root := t.TempDir()
	cache, err := NewCache(root)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("verified artifact")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	artifact := Artifact{ID: "artifact", URL: "https://example.invalid/file", Integrity: Integrity{Algorithm: IntegritySHA256, Value: digest}}
	fetcher := &fakeFetcher{data: data}
	path, reused, err := cache.Ensure(context.Background(), artifact, fetcher)
	if err != nil || reused || fetcher.calls.Load() != 1 {
		t.Fatalf("first Ensure() = %q, %t, %v, calls %d", path, reused, err, fetcher.calls.Load())
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cache file = %v, %v", info, err)
	}
	directory, err := os.Stat(filepath.Dir(path))
	if err != nil || directory.Mode().Perm() != 0o700 {
		t.Fatalf("cache directory = %v, %v", directory, err)
	}
	if second, reused, err := cache.Ensure(context.Background(), artifact, fetcher); err != nil || !reused || second != path || fetcher.calls.Load() != 1 {
		t.Fatalf("reuse Ensure() = %q, %t, %v, calls %d", second, reused, err, fetcher.calls.Load())
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, reused, err := cache.Ensure(context.Background(), artifact, fetcher); err != nil || !reused {
		t.Fatalf("permission repair Ensure() = %t, %v", reused, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("repaired cache permissions = %v, %v", info, err)
	}
	if err := os.WriteFile(path, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, reused, err := cache.Ensure(context.Background(), artifact, fetcher); err != nil || reused || fetcher.calls.Load() != 2 {
		t.Fatalf("corrupt Ensure() = %t, %v, calls %d", reused, err, fetcher.calls.Load())
	}
}

func TestCacheRejectsFetcherIntegrityFailureWithoutPublishing(t *testing.T) {
	root := t.TempDir()
	cache, _ := NewCache(root)
	artifact := Artifact{ID: "artifact", URL: "https://example.invalid/file", Integrity: Integrity{Algorithm: IntegritySHA256, Value: strings.Repeat("0", 64)}}
	if path, _, err := cache.Ensure(context.Background(), artifact, &fakeFetcher{data: []byte("wrong")}); err == nil || path != "" {
		t.Fatalf("Ensure() = %q, %v", path, err)
	}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(cacheDirectory)))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("cache published failed artifact: %#v", entries)
	}
}

func TestConcurrentCacheResolutionFetchesOnce(t *testing.T) {
	root := t.TempDir()
	cache, _ := NewCache(root)
	data := []byte("artifact")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	artifact := Artifact{ID: "artifact", URL: "https://example.invalid/file", Integrity: Integrity{Algorithm: IntegritySHA256, Value: digest}}
	gate := make(chan struct{})
	fetcher := &fakeFetcher{data: data, gate: gate}
	const count = 8
	results := make(chan error, count)
	var group sync.WaitGroup
	for range count {
		group.Add(1)
		go func() {
			defer group.Done()
			_, _, err := cache.Ensure(context.Background(), artifact, fetcher)
			results <- err
		}()
	}
	close(gate)
	group.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	if fetcher.calls.Load() != 1 {
		t.Fatalf("fetch calls = %d", fetcher.calls.Load())
	}
}

func TestCacheLockWaitHonorsCancellation(t *testing.T) {
	root := t.TempDir()
	cache, _ := NewCache(root)
	data := []byte("artifact")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	artifact := Artifact{ID: "artifact", URL: "https://example.invalid/file", Integrity: Integrity{Algorithm: IntegritySHA256, Value: digest}}
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	fetcher := &fakeFetcher{data: data, gate: gate, started: started}
	first := make(chan error, 1)
	go func() {
		_, _, err := cache.Ensure(context.Background(), artifact, fetcher)
		first <- err
	}()
	<-started
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := cache.Ensure(cancelled, artifact, fetcher); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Ensure() error = %v", err)
	}
	close(gate)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

func TestArtifactRetryIdentityConflict(t *testing.T) {
	locked := Artifact{ID: "same", URL: "https://allowed.test/a", Integrity: Integrity{Algorithm: IntegritySHA256, Value: strings.Repeat("a", 64)}}
	if !SameArtifact(locked, locked) {
		t.Fatal("identical artifact did not match")
	}
	candidate := locked
	candidate.Integrity.Value = strings.Repeat("b", 64)
	err := &ConflictError{Locked: locked, Candidate: candidate}
	if SameArtifact(locked, candidate) || !errors.Is(err, ErrConflict) {
		t.Fatalf("retry identity = %t, %v", SameArtifact(locked, candidate), err)
	}
}
