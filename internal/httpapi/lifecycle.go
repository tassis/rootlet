package httpapi

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tassis/rootlet/internal/lifecycle"
	java "github.com/tassis/rootlet/internal/runtime/java"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

type runtimeOutput struct {
	ServerEpoch string `header:"X-Rootlet-Epoch" doc:"Opaque identity of the Manager producing this snapshot."`
	Body        lifecycle.RuntimeSnapshot
}
type preparationOutput struct {
	ServerEpoch string `header:"X-Rootlet-Epoch" doc:"Opaque identity of the Manager producing this preparation snapshot."`
	Body        lifecycle.PreparationSnapshot
}
type logsInput struct {
	After    uint64 `query:"after"`
	Snapshot bool   `query:"snapshot" doc:"Read the complete retained history and its atomic cursor instead of a single incremental batch."`
}
type logsOutput struct {
	ServerEpoch string `header:"X-Rootlet-Epoch" doc:"Opaque identity of the Manager producing this snapshot."`
	Body        lifecycle.LogBatch
}
type actionOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}
type commandInput struct {
	Body struct {
		Command string `json:"command" minLength:"1" maxLength:"512"`
	}
}

func registerLifecycleRoutes(api huma.API, manager *lifecycle.Manager) {
	h := &lifecycleHandler{manager: manager}
	huma.Get(api, "/api/v1/instance/runtime", h.runtime)
	huma.Get(api, "/api/v1/instance/preparation", h.preparation)
	huma.Get(api, "/api/v1/instance/logs", h.logs)
	huma.Post(api, "/api/v1/instance/start", h.start)
	huma.Post(api, "/api/v1/instance/prepare", h.prepare)
	huma.Post(api, "/api/v1/instance/stop", h.stop)
	huma.Post(api, "/api/v1/instance/command", h.command)
}

type lifecycleHandler struct{ manager *lifecycle.Manager }

func (h *lifecycleHandler) runtime(ctx context.Context, input *struct{}) (*runtimeOutput, error) {
	return &runtimeOutput{ServerEpoch: h.manager.ServerEpoch(), Body: h.manager.Runtime()}, nil
}

func (h *lifecycleHandler) preparation(ctx context.Context, input *struct{}) (*preparationOutput, error) {
	return &preparationOutput{ServerEpoch: h.manager.ServerEpoch(), Body: h.manager.Preparation()}, nil
}

func (h *lifecycleHandler) logs(ctx context.Context, input *logsInput) (*logsOutput, error) {
	if input.Snapshot {
		if input.After != 0 {
			return nil, huma.Error400BadRequest("snapshot cannot be combined with a nonzero after cursor")
		}
		return &logsOutput{ServerEpoch: h.manager.ServerEpoch(), Body: h.manager.LogSnapshot()}, nil
	}
	return &logsOutput{ServerEpoch: h.manager.ServerEpoch(), Body: h.manager.Logs(input.After)}, nil
}

func (h *lifecycleHandler) start(ctx context.Context, input *struct{}) (*actionOutput, error) {
	if err := h.manager.StartContext(ctx); err != nil {
		return nil, startAPIError(err, h.manager.Instance().Deployment.PreparationError)
	}
	return message("server start requested"), nil
}

func (h *lifecycleHandler) prepare(ctx context.Context, input *struct{}) (*actionOutput, error) {
	if err := h.manager.PrepareContext(ctx); err != nil {
		return nil, prepareAPIError(err, h.manager.Instance().Deployment.PreparationError)
	}
	return message("instance prepared"), nil
}

func (h *lifecycleHandler) stop(ctx context.Context, input *struct{}) (*actionOutput, error) {
	if err := h.manager.Stop(ctx); err != nil {
		return nil, stopAPIError(err)
	}
	return message("server stop requested"), nil
}

func (h *lifecycleHandler) command(ctx context.Context, input *commandInput) (*actionOutput, error) {
	if err := h.manager.SendCommand(ctx, input.Body.Command); err != nil {
		return nil, commandAPIError(err)
	}
	return message("command sent"), nil
}

func startAPIError(err error, preparationError string) error {
	return lifecycleAPIError(err, preparationError, "The server could not be started.")
}

func prepareAPIError(err error, preparationError string) error {
	return lifecycleAPIError(err, preparationError, "The instance could not be prepared.")
}

func lifecycleAPIError(err error, preparationError, internalMessage string) error {
	var javaExternal *java.ExternalError
	var javaIntegrity *java.IntegrityError
	var problem *server.Problem
	if errors.As(err, &problem) {
		if (problem.Category == server.ProblemUnavailable || problem.Category == server.ProblemIntegrity) && preparationError != "" {
			return huma.Error502BadGateway(sanitizedPublicText(preparationError))
		}
		return problemAPIError(err, internalMessage+" Review Rootlet logs for details.")
	}
	if errors.As(err, &javaExternal) || errors.As(err, &javaIntegrity) {
		detail := "A required provider resource was unavailable or failed trust verification."
		if preparationError != "" {
			detail = sanitizedPublicText(preparationError)
		}
		return huma.Error502BadGateway(detail)
	}
	var javaValidation *java.ValidationError
	var invalidDocument *serverstate.InvalidDocumentError
	var unsupportedVersion *serverstate.UnsupportedVersionError
	if errors.Is(err, lifecycle.ErrOperationInProgress) || errors.Is(err, lifecycle.ErrUnsupportedCapability) || errors.Is(err, lifecycle.ErrSetupIncomplete) ||
		errors.Is(err, serverstate.ErrNotFound) || errors.Is(err, serverstate.ErrConflict) || errors.Is(err, server.ErrIdentityImmutable) ||
		errors.Is(err, server.ErrProviderArtifactConflict) || errors.Is(err, java.ErrInstallLocked) || errors.Is(err, java.ErrManagedSlotConflict) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &javaValidation) || errors.As(err, &invalidDocument) || errors.As(err, &unsupportedVersion) {
		detail := "The instance lifecycle request conflicts with its current state or capabilities."
		if preparationError != "" {
			detail = sanitizedPublicText(preparationError)
		}
		return huma.Error409Conflict(detail)
	}
	return huma.Error500InternalServerError(internalMessage + " Review Rootlet logs for details.")
}

func stopAPIError(err error) error {
	if errors.Is(err, lifecycle.ErrOperationInProgress) {
		return huma.Error409Conflict("Another instance operation is already in progress.")
	}
	return huma.Error409Conflict("The server could not be stopped. Review its runtime state and Rootlet logs.")
}

func commandAPIError(error) error {
	return huma.Error409Conflict("The command could not be sent. Review the server runtime state and Rootlet logs.")
}

func message(text string) *actionOutput {
	output := &actionOutput{}
	output.Body.Message = text
	return output
}
