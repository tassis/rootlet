package serverconfig

import (
	"errors"
	"reflect"

	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

var (
	ErrProviderArtifactConflict  = server.ErrProviderArtifactConflict
	ErrManagedCompletionConflict = errors.New("managed generated launch differs from completed local state")
)

type UpdateRequest struct {
	Expected   serverstate.State `json:"expected"`
	Definition server.Definition `json:"definition"`
	Local      server.LocalState `json:"local"`
}

// Service applies mutation policy. Portable owns multi-file adoption/export
// transactions; ordinary mutations use the store's atomic expected-revision Save.
type Service struct {
	*serverstate.Portable
	store *serverstate.Store
}

func NewService(store *serverstate.Store) *Service {
	return &Service{Portable: serverstate.NewPortable(store), store: store}
}

func (s *Service) Update(request UpdateRequest) (serverstate.Document, serverstate.State, error) {
	current, state, err := s.store.Load()
	if err != nil {
		return serverstate.Document{}, state, err
	}
	if !state.Equal(request.Expected) {
		return serverstate.Document{}, state, &serverstate.ConflictError{Path: s.store.Path(), Expected: request.Expected, Current: state}
	}
	if !localSetupUpdateAllowed(current.Local.Setup, request.Local.Setup) {
		return serverstate.Document{}, state, server.ErrIdentityImmutable
	}
	request.Local.Setup = current.Local.Setup
	if len(request.Local.ProviderState) > 0 && string(request.Local.ProviderState) != "null" && !reflect.DeepEqual(request.Local.ProviderState, current.Local.ProviderState) {
		return serverstate.Document{}, state, server.ErrIdentityImmutable
	}
	request.Local.ProviderState = current.Local.ProviderState
	request.Local.IdentityLocked = current.Local.IdentityLocked
	if !current.Local.IdentityInUse() {
		runtimeID := ""
		if request.Local.Java != nil {
			runtimeID = request.Local.Java.Runtime
		}
		return s.Portable.UpdateDraft(request.Definition, request.Expected, runtimeID)
	}
	if err := s.store.ValidateUsedUpdate(current.Definition, request.Definition); err != nil {
		return serverstate.Document{}, state, err
	}
	document := serverstate.Document{FormatVersion: serverstate.FormatVersion, Definition: request.Definition, Local: request.Local}
	next, err := s.store.Save(document, request.Expected)
	return document, next, err
}

func localSetupUpdateAllowed(current, requested server.LocalSetup) bool {
	if reflect.DeepEqual(current, requested) {
		return true
	}
	if current.Mode != requested.Mode {
		return false
	}
	switch current.Mode {
	case server.SetupManaged:
		return requested.Managed != nil && reflect.DeepEqual(*requested.Managed, server.ManagedLocalState{}) && requested.Hook == nil && requested.External == nil
	case server.SetupHook:
		return requested.Hook != nil && reflect.DeepEqual(*requested.Hook, server.HookLocalState{}) && requested.Managed == nil && requested.External == nil
	case server.SetupExternal:
		return requested.External != nil && reflect.DeepEqual(*requested.External, server.ExternalLocalState{}) && requested.Managed == nil && requested.Hook == nil
	default:
		return false
	}
}

func (s *Service) CommitHookCompletion(expected serverstate.State) (serverstate.Document, serverstate.State, error) {
	document, state, err := s.store.Load()
	if err != nil {
		return serverstate.Document{}, state, err
	}
	if !state.Equal(expected) {
		return serverstate.Document{}, state, &serverstate.ConflictError{Path: s.store.Path(), Expected: expected, Current: state}
	}
	if document.Definition.Setup.Mode != server.SetupHook || document.Local.Setup.Hook == nil {
		return serverstate.Document{}, state, errors.New("Hook completion requires Hook setup authority")
	}
	fingerprint := document.Local.Setup.Hook.Fingerprint
	document.Local.Setup.Hook.CompletedFingerprint = &fingerprint
	next, err := s.store.Save(document, expected)
	if err != nil {
		return serverstate.Document{}, state, err
	}
	return document, next, nil
}

func (s *Service) LockProviderArtifact(expected serverstate.State, candidate server.ProviderArtifact) (server.ProviderArtifact, serverstate.State, bool, error) {
	document, state, err := s.store.Load()
	if err != nil {
		return server.ProviderArtifact{}, state, false, err
	}
	if !state.Equal(expected) {
		return server.ProviderArtifact{}, state, false, &serverstate.ConflictError{Path: s.store.Path(), Expected: expected, Current: state}
	}
	managed := document.Local.Setup.Managed
	if document.Definition.Setup.Mode != server.SetupManaged || managed == nil || managed.InstallerInput.Source != "provider" {
		return server.ProviderArtifact{}, state, false, errors.New("provider artifact locking requires provider-backed managed setup")
	}
	if err := server.ValidateProviderArtifact(candidate); err != nil {
		return server.ProviderArtifact{}, state, false, err
	}
	if managed.InstallerInput.ProviderArtifact != nil {
		locked := *managed.InstallerInput.ProviderArtifact
		if !reflect.DeepEqual(locked, candidate) {
			return locked, state, true, ErrProviderArtifactConflict
		}
		return locked, state, true, nil
	}
	managed.InstallerInput.ProviderArtifact = &candidate
	next, err := s.store.Save(document, expected)
	if err != nil {
		return server.ProviderArtifact{}, state, false, err
	}
	return candidate, next, false, nil
}

func (s *Service) CommitManagedCompletion(expected serverstate.State, launch server.GeneratedLaunch) (serverstate.Document, serverstate.State, error) {
	document, state, err := s.store.Load()
	if err != nil {
		return serverstate.Document{}, state, err
	}
	if !state.Equal(expected) {
		return serverstate.Document{}, state, &serverstate.ConflictError{Path: s.store.Path(), Expected: expected, Current: state}
	}
	managed := document.Local.Setup.Managed
	if document.Definition.Setup.Mode != server.SetupManaged || managed == nil {
		return serverstate.Document{}, state, errors.New("managed completion requires managed setup authority")
	}
	if managed.InstallerInput.Source == "provider" && managed.InstallerInput.ProviderArtifact == nil {
		return serverstate.Document{}, state, errors.New("managed provider artifact must be locked before completion")
	}
	if managed.Completed {
		if managed.GeneratedLaunch == nil || !reflect.DeepEqual(*managed.GeneratedLaunch, launch) {
			return serverstate.Document{}, state, ErrManagedCompletionConflict
		}
		return document, state, nil
	}
	managed.GeneratedLaunch = &launch
	managed.Completed = true
	next, err := s.store.Save(document, expected)
	if err != nil {
		return serverstate.Document{}, state, err
	}
	return document, next, nil
}
