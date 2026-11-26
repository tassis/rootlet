package httpapi

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

func problemAPIError(err error, fallback string) error {
	var problem *server.Problem
	if errors.As(err, &problem) {
		message := sanitizedPublicText(problem.Message)
		if message == "" {
			message = fallback
		}
		switch problem.Category {
		case server.ProblemInvalid:
			return huma.Error400BadRequest(message)
		case server.ProblemConflict:
			return huma.Error409Conflict(message)
		case server.ProblemUnavailable, server.ProblemIntegrity:
			return huma.Error502BadGateway(message)
		default:
			return huma.Error500InternalServerError(message)
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, server.ErrIdentityImmutable) || errors.Is(err, server.ErrProviderArtifactConflict) || errors.Is(err, serverstate.ErrConflict) || errors.Is(err, serverstate.ErrAlreadyInitialized) || errors.Is(err, serverstate.ErrNotFound) {
		return huma.Error409Conflict("The operation conflicts with the current instance state.")
	}
	var invalid *serverstate.InvalidDocumentError
	if errors.As(err, &invalid) {
		return huma.Error400BadRequest("Instance configuration is invalid.")
	}
	return huma.Error500InternalServerError(fallback)
}
