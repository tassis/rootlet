package managed

import (
	"context"
	"errors"

	"github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

type Resolver func(context.Context) (Artifact, error)

type ArtifactLocker interface {
	LockProviderArtifact(instanceconfig.State, Artifact) (Artifact, instanceconfig.State, bool, error)
}

type Acquirer struct {
	HTTP  *HTTP
	Cache *Cache
	Lock  ArtifactLocker
}

type Acquisition struct {
	Artifact    Artifact
	State       instanceconfig.State
	CachePath   string
	LockReused  bool
	CacheReused bool
}

func (a *Acquirer) Acquire(ctx context.Context, expected instanceconfig.State, locked *Artifact, resolve Resolver) (Acquisition, error) {
	return a.AcquireValidated(ctx, expected, locked, resolve, nil)
}

func (a *Acquirer) AcquireValidated(ctx context.Context, expected instanceconfig.State, locked *Artifact, resolve Resolver, validate func(Artifact) error) (Acquisition, error) {
	if a == nil || a.HTTP == nil || a.Cache == nil || a.Lock == nil {
		return Acquisition{}, errors.New("managed artifact acquirer is not configured")
	}
	artifact := Artifact{}
	state := expected
	lockReused := locked != nil
	if locked != nil {
		reportProgress(ctx, ProgressUpdate{Stage: ProgressProviderMetadata, State: ProgressSkipped, Action: "Reusing locked provider metadata"})
		artifact = *locked
		if err := validateIntegrity(artifact.Integrity); err != nil {
			return Acquisition{}, err
		}
		if validate != nil {
			if err := validate(artifact); err != nil {
				return Acquisition{}, err
			}
		}
	} else {
		reportProgress(ctx, ProgressUpdate{Stage: ProgressProviderMetadata, State: ProgressRunning, Action: "Resolving provider metadata"})
		if resolve == nil {
			return Acquisition{}, errors.New("managed artifact resolver is required before the artifact is locked")
		}
		candidate, err := resolve(ctx)
		if err != nil {
			return Acquisition{}, err
		}
		candidate, err = a.HTTP.ResolveArtifact(ctx, candidate)
		if err != nil {
			return Acquisition{}, err
		}
		if validate != nil {
			if err := validate(candidate); err != nil {
				return Acquisition{}, err
			}
		}
		artifact, state, lockReused, err = a.Lock.LockProviderArtifact(expected, candidate)
		if err != nil {
			if errors.Is(err, server.ErrProviderArtifactConflict) {
				return Acquisition{}, &ConflictError{Locked: artifact, Candidate: candidate}
			}
			return Acquisition{}, err
		}
		reportProgress(ctx, ProgressUpdate{Stage: ProgressProviderMetadata, State: ProgressCompleted, Action: "Provider metadata resolved and locked"})
	}
	path, cacheReused, err := a.Cache.Ensure(ctx, artifact, a.HTTP)
	if err != nil {
		return Acquisition{}, err
	}
	return Acquisition{Artifact: artifact, State: state, CachePath: path, LockReused: lockReused, CacheReused: cacheReused}, nil
}
