package managed

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

const (
	IntegritySHA1   = "sha1"
	IntegritySHA256 = "sha256"
)

var (
	ErrPolicy    = errors.New("managed provider trust policy rejected the response")
	ErrExternal  = errors.New("managed provider request failed")
	ErrIntegrity = errors.New("managed provider artifact integrity check failed")
	ErrConflict  = errors.New("managed provider artifact identity changed after it was locked")
)

type Artifact = rootletinstance.ProviderArtifact
type Integrity = rootletinstance.Integrity

type PolicyError struct{ Message string }

func (e *PolicyError) Error() string { return e.Message + ": " + ErrPolicy.Error() }
func (e *PolicyError) Unwrap() error { return ErrPolicy }

type ExternalError struct {
	Operation string
	Err       error
}

func (e *ExternalError) Error() string { return fmt.Sprintf("%s: %v", e.Operation, e.Err) }
func (e *ExternalError) Unwrap() error { return errors.Join(ErrExternal, e.Err) }

type IntegrityError struct {
	Expected string
	Actual   string
}

func (e *IntegrityError) Error() string {
	return fmt.Sprintf("expected %s, got %s: %v", e.Expected, e.Actual, ErrIntegrity)
}
func (e *IntegrityError) Unwrap() error { return ErrIntegrity }

type ConflictError struct {
	Locked    Artifact
	Candidate Artifact
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("locked artifact %q differs from candidate %q: %v", e.Locked.ID, e.Candidate.ID, ErrConflict)
}
func (e *ConflictError) Unwrap() error { return ErrConflict }

type ArtifactFetcher interface {
	FetchArtifact(context.Context, Artifact, io.Writer) error
}

func SameArtifact(left, right Artifact) bool {
	return left.ID == right.ID && left.URL == right.URL && left.Integrity == right.Integrity
}

func validateIntegrity(integrity Integrity) error {
	size := 0
	switch integrity.Algorithm {
	case IntegritySHA1:
		size = sha1.Size
	case IntegritySHA256:
		size = sha256.Size
	default:
		return &PolicyError{Message: fmt.Sprintf("integrity algorithm %q is not supported", integrity.Algorithm)}
	}
	if len(integrity.Value) != size*2 || strings.ToLower(integrity.Value) != integrity.Value {
		return &PolicyError{Message: "artifact integrity value is not a canonical lowercase digest"}
	}
	decoded, err := hex.DecodeString(integrity.Value)
	if err != nil || len(decoded) != size {
		return &PolicyError{Message: "artifact integrity value is invalid"}
	}
	return nil
}

// Same-origin sidecars are corruption signals, not independent authenticity roots.
// Rootlet verifies provider-selected installers, but provider installer transitive
// downloads remain trusted provider behavior in the v1 trust model.
