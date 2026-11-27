package httpapi

import (
	"errors"
	"fmt"
	"os"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tassis/rootlet/internal/lifecycle"
	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
	"github.com/tassis/rootlet/internal/server"
	rootsettings "github.com/tassis/rootlet/internal/settings"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

// Unknown helper failures may follow an already committed rename/activation.
// This is an invalidation, never a success acknowledgment. Definite pre-write
// validation/conflict rejections do not cause spurious refreshes.
func notifyInstanceMutation(changed func(), err error) {
	if changed == nil {
		return
	}
	if err != nil {
		var settingsValidation *rootsettings.ValidationError
		var javaValidation *runtimejava.ValidationError
		var problem *server.Problem
		if errors.Is(err, rootsettings.ErrConflict) || errors.Is(err, runtimejava.ErrInstallLocked) || errors.Is(err, runtimejava.ErrManagedSlotConflict) || errors.As(err, &settingsValidation) || errors.As(err, &javaValidation) || (errors.As(err, &problem) && (problem.Category == server.ProblemInvalid || problem.Category == server.ProblemConflict)) {
			return
		}
	}
	changed()
}

func requestState(exists bool, revision *string, field string) (serverstate.State, error) {
	if !exists {
		if revision != nil {
			return serverstate.State{}, fmt.Errorf("%s must be null when the file was absent", field)
		}
		return serverstate.State{}, nil
	}
	if revision == nil || len(*revision) != 64 {
		return serverstate.State{}, fmt.Errorf("%s must be the current 64-character revision when the file exists", field)
	}
	return serverstate.State{Exists: true, Revision: *revision}, nil
}

func instanceConfigurationAPIError(err error, action string) error {
	var problem *server.Problem
	if errors.As(err, &problem) {
		return problemAPIError(err, action)
	}
	if errors.Is(err, lifecycle.ErrInstanceConfigurationLocked) {
		return huma.Error409Conflict("Instance configuration cannot be changed while an instance operation is active.")
	}
	if errors.Is(err, serverstate.ErrConflict) {
		return huma.Error409Conflict("Instance configuration changed. Refresh it and retry the update.")
	}
	if errors.Is(err, server.ErrIdentityImmutable) {
		return huma.Error409Conflict("Instance identity is fixed after setup or execution starts.")
	}
	var invalid *serverstate.InvalidDocumentError
	if errors.As(err, &invalid) {
		if invalid.Revision != "" {
			return huma.Error409Conflict("Stored instance configuration is invalid. Repair it before editing.")
		}
		return huma.Error400BadRequest("Instance configuration is invalid.")
	}
	var unsupported *serverstate.UnsupportedVersionError
	if errors.As(err, &unsupported) {
		return huma.Error409Conflict("Stored instance configuration uses an unsupported format version.")
	}
	var pathErr *serverstate.PathError
	if errors.As(err, &pathErr) {
		return huma.Error500InternalServerError(action)
	}
	return huma.Error400BadRequest("Instance configuration request is invalid.")
}

func instanceReadAPIError(err error, action string) error {
	if errors.Is(err, serverstate.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return huma.Error409Conflict("Instance configuration is not initialized.")
	}
	var invalid *serverstate.InvalidDocumentError
	var unsupported *serverstate.UnsupportedVersionError
	if errors.As(err, &invalid) || errors.As(err, &unsupported) {
		return huma.Error409Conflict("Stored instance configuration is invalid or unsupported.")
	}
	var pathErr *serverstate.PathError
	if errors.As(err, &pathErr) {
		return huma.Error500InternalServerError(action)
	}
	return huma.Error500InternalServerError(action)
}

func instanceMutationAPIError(err error, action string) error {
	if errors.Is(err, lifecycle.ErrInstanceConfigurationLocked) {
		return huma.Error409Conflict("Instance configuration cannot be changed while an instance operation is active.")
	}
	if errors.Is(err, serverstate.ErrConflict) || errors.Is(err, serverstate.ErrDestinationConflict) {
		return huma.Error409Conflict("Instance state changed. Refresh it and retry the operation.")
	}
	if errors.Is(err, serverstate.ErrAlreadyInitialized) {
		return huma.Error409Conflict("The instance is already initialized.")
	}
	if errors.Is(err, server.ErrIdentityImmutable) {
		return huma.Error409Conflict("Instance identity is fixed after setup or execution starts.")
	}
	if errors.Is(err, serverstate.ErrInvalidManifest) || errors.Is(err, serverstate.ErrExportConfirmation) {
		return huma.Error400BadRequest("The instance operation request is invalid or missing confirmation.")
	}
	var invalid *serverstate.InvalidDocumentError
	var unsupported *serverstate.UnsupportedVersionError
	if errors.As(err, &invalid) || errors.As(err, &unsupported) {
		return huma.Error409Conflict("Stored instance configuration is invalid or unsupported.")
	}
	var pathErr *serverstate.PathError
	if errors.As(err, &pathErr) {
		return huma.Error500InternalServerError(action)
	}
	return huma.Error500InternalServerError(action)
}
