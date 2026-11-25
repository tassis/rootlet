package managed

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const cacheDirectory = ".rootlet/cache/setup"

var cacheLocks sync.Map

type cacheLock chan struct{}

type Cache struct{ root string }

func NewCache(root string) (*Cache, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &Cache{root: absolute}, nil
}

func (c *Cache) Ensure(ctx context.Context, artifact Artifact, fetcher ArtifactFetcher) (string, bool, error) {
	if err := validateIntegrity(artifact.Integrity); err != nil {
		return "", false, err
	}
	name := artifact.Integrity.Algorithm + "-" + artifact.Integrity.Value
	key := filepath.Join(c.root, filepath.FromSlash(cacheDirectory), name)
	candidate := make(cacheLock, 1)
	candidate <- struct{}{}
	lockValue, _ := cacheLocks.LoadOrStore(key, candidate)
	lock := lockValue.(cacheLock)
	select {
	case <-lock:
		defer func() { lock <- struct{}{} }()
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
	if err := c.secureCacheDirectory(); err != nil {
		return "", false, err
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactCache, State: ProgressRunning, Action: "Checking verified artifact cache"})
	if valid, err := c.validCached(ctx, name, artifact); err != nil {
		return "", false, err
	} else if valid {
		reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactCache, State: ProgressCompleted, Action: "Verified cached provider artifact"})
		reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactDownload, State: ProgressSkipped, Action: "Artifact download skipped; verified cache is available"})
		reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactVerify, State: ProgressCompleted, Action: "Cached provider artifact passed integrity verification"})
		return key, true, nil
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactCache, State: ProgressCompleted, Action: "No valid cached provider artifact was found"})
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	root, err := os.OpenRoot(c.root)
	if err != nil {
		return "", false, err
	}
	defer root.Close()
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", false, err
	}
	temporaryName := filepath.Join(filepath.FromSlash(cacheDirectory), ".tmp-"+hex.EncodeToString(random[:]))
	temporary, err := root.OpenFile(temporaryName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return "", false, err
	}
	cleanup := func() { _ = root.Remove(temporaryName) }
	reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactDownload, State: ProgressRunning, Action: "Downloading provider artifact"})
	if err := fetcher.FetchArtifact(ctx, artifact, temporary); err != nil {
		temporary.Close()
		cleanup()
		return "", false, err
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactDownload, State: ProgressCompleted, Action: "Provider artifact downloaded"})
	if _, err := temporary.Seek(0, io.SeekStart); err != nil {
		temporary.Close()
		cleanup()
		return "", false, err
	}
	hasher, err := integrityHasher(artifact.Integrity.Algorithm)
	if err != nil {
		temporary.Close()
		cleanup()
		return "", false, err
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactVerify, State: ProgressRunning, Action: "Verifying downloaded provider artifact"})
	if _, err := io.Copy(hasher, contextReader{ctx: ctx, reader: temporary}); err != nil {
		temporary.Close()
		cleanup()
		return "", false, err
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != artifact.Integrity.Value {
		temporary.Close()
		cleanup()
		return "", false, &IntegrityError{Expected: artifact.Integrity.Value, Actual: actual}
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactVerify, State: ProgressCompleted, Action: "Provider artifact passed integrity verification"})
	if err := errors.Join(temporary.Sync(), temporary.Close()); err != nil {
		cleanup()
		return "", false, err
	}
	finalName := filepath.Join(filepath.FromSlash(cacheDirectory), name)
	_ = root.Remove(finalName)
	if err := root.Rename(temporaryName, finalName); err != nil {
		cleanup()
		return "", false, err
	}
	if err := root.Chmod(finalName, 0o600); err != nil {
		return "", false, err
	}
	return key, false, nil
}

func (c *Cache) validCached(ctx context.Context, name string, artifact Artifact) (bool, error) {
	root, err := os.OpenRoot(c.root)
	if err != nil {
		return false, err
	}
	defer root.Close()
	path := filepath.Join(filepath.FromSlash(cacheDirectory), name)
	declared, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if declared.Mode()&os.ModeSymlink != 0 || !declared.Mode().IsRegular() {
		if err := root.Remove(path); err != nil {
			return false, err
		}
		return false, nil
	}
	file, err := root.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, fmt.Errorf("inspect cached artifact: %w", err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(declared, info) {
		return false, errors.New("cached artifact changed while it was opened")
	}
	hasher, err := integrityHasher(artifact.Integrity.Algorithm)
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(hasher, contextReader{ctx: ctx, reader: file}); err != nil {
		return false, err
	}
	if hex.EncodeToString(hasher.Sum(nil)) != artifact.Integrity.Value {
		if err := root.Remove(path); err != nil {
			return false, err
		}
		return false, nil
	}
	if info.Mode().Perm() != 0o600 {
		if err := root.Chmod(path, 0o600); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (c *Cache) secureCacheDirectory() error {
	root, err := os.OpenRoot(c.root)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.FromSlash(cacheDirectory), 0o700); err != nil {
		return err
	}
	for _, path := range []string{".rootlet", ".rootlet/cache", cacheDirectory} {
		info, err := root.Lstat(filepath.FromSlash(path))
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("cache directory %q is not a real directory", path)
		}
		if err := root.Chmod(filepath.FromSlash(path), 0o700); err != nil {
			return err
		}
	}
	return nil
}
