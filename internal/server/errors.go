package server

import (
	"errors"
	"fmt"
)

var (
	ErrProviderArtifactConflict = errors.New("managed provider artifact differs from the locked local artifact")
	ErrIdentityImmutable        = errors.New("instance identity cannot be changed after setup or execution starts")
	ErrSetupIncomplete          = errors.New("instance setup is incomplete")
	ErrUnsupportedCapability    = errors.New("instance capability is not supported")
	ErrOperationInProgress      = errors.New("instance operation is in progress")
)

type SetupIncompleteError struct {
	Mode string
}

func (e *SetupIncompleteError) Error() string {
	return fmt.Sprintf("%s setup is incomplete; Start must prepare the instance before launch", e.Mode)
}

func (e *SetupIncompleteError) Unwrap() error { return ErrSetupIncomplete }

type UnsupportedCapabilityError struct {
	Capability string
	Detail     string
}

func (e *UnsupportedCapabilityError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("%s: %v", e.Capability, ErrUnsupportedCapability)
	}
	return fmt.Sprintf("%s: %s: %v", e.Capability, e.Detail, ErrUnsupportedCapability)
}

func (e *UnsupportedCapabilityError) Unwrap() error { return ErrUnsupportedCapability }

type OperationInProgressError struct {
	Operation string
}

func (e *OperationInProgressError) Error() string {
	return fmt.Sprintf("%s: %v", e.Operation, ErrOperationInProgress)
}

func (e *OperationInProgressError) Unwrap() error { return ErrOperationInProgress }
