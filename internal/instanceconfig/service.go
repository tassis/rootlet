package instanceconfig

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/manifest"
)

type BootstrapSource string

const (
	BootstrapSourceRoot   BootstrapSource = "root"
	BootstrapSourceUpload BootstrapSource = "upload"
)

var (
	ErrInvalidManifest           = errors.New("instance manifest is not valid")
	ErrManifestNotFound          = errors.New("instance manifest does not exist")
	ErrAlreadyInitialized        = errors.New("Rootlet instance configuration already exists")
	ErrResetRequired             = errors.New("changing adopted instance identity requires a destructive reset")
	ErrProviderArtifactConflict  = errors.New("managed provider artifact differs from the locked local artifact")
	ErrManagedCompletionConflict = errors.New("managed generated launch differs from completed local state")
	ErrDestinationConflict       = errors.New("instance manifest destination changed since preview")
	ErrExportConfirmation        = errors.New("overwriting instance.toml requires confirmation")
)

type BootstrapRequest struct {
	Source      BootstrapSource `json:"source"`
	Content     string          `json:"content,omitempty"`
	JavaRuntime string          `json:"javaRuntime,omitempty"`
}

type AdoptionResult struct {
	Document    Document                     `json:"document"`
	State       State                        `json:"state"`
	Adopted     bool                         `json:"adopted"`
	Diagnostics []rootletinstance.Diagnostic `json:"diagnostics"`
}

type ManifestInspection struct {
	Exists      bool                         `json:"exists"`
	Valid       bool                         `json:"valid"`
	Diagnostics []rootletinstance.Diagnostic `json:"diagnostics"`
}

type UpdateRequest struct {
	Expected   State                      `json:"expected"`
	Definition rootletinstance.Definition `json:"definition"`
	Local      rootletinstance.LocalState `json:"local"`
}

type ExportPreview struct {
	Content          string `json:"content"`
	LocalState       State  `json:"localState"`
	DestinationState State  `json:"destinationState"`
}

type ExportOverwriteRequest struct {
	ExpectedLocal       State `json:"expectedLocal"`
	ExpectedDestination State `json:"expectedDestination"`
	ConfirmOverwrite    bool  `json:"confirmOverwrite"`
}

type InvalidManifestError struct {
	Diagnostics []rootletinstance.Diagnostic
}

func (e *InvalidManifestError) Error() string { return ErrInvalidManifest.Error() }
func (e *InvalidManifestError) Unwrap() error { return ErrInvalidManifest }

type DestinationConflictError struct {
	Path     string
	Expected State
	Current  State
}

func (e *DestinationConflictError) Error() string {
	return fmt.Sprintf("%s: %v", e.Path, ErrDestinationConflict)
}

func (e *DestinationConflictError) Unwrap() error { return ErrDestinationConflict }

type Service struct {
	store                      *Store
	manifestPath               string
	manifestLock               *sync.Mutex
	beforeAdoptionVerification func()
}

func NewService(store *Store) *Service {
	manifestPath := filepath.Join(store.root, manifest.InstanceFileName)
	lockKey := normalizedLockKey(filepath.Join(store.canonicalRoot, manifest.InstanceFileName), runtime.GOOS == "windows" || runtime.GOOS == "darwin")
	return &Service{store: store, manifestPath: manifestPath, manifestLock: lockForPath(lockKey)}
}

func (s *Service) EnsureAdopted() (AdoptionResult, error) {
	document, state, err := s.store.Load()
	if err != nil {
		return AdoptionResult{State: state}, err
	}
	return AdoptionResult{Document: document, State: state, Adopted: false, Diagnostics: []rootletinstance.Diagnostic{}}, nil
}

func (s *Service) InspectManifest() (ManifestInspection, error) {
	s.manifestLock.Lock()
	defer s.manifestLock.Unlock()
	data, state, _, err := readRegularFile(s.manifestPath, false)
	if errors.Is(err, os.ErrNotExist) {
		return ManifestInspection{Diagnostics: []rootletinstance.Diagnostic{}}, nil
	}
	if err != nil {
		return ManifestInspection{}, err
	}
	parsed := manifest.ParseInstance(data)
	return ManifestInspection{Exists: state.Exists, Valid: parsed.Valid(), Diagnostics: append([]rootletinstance.Diagnostic{}, parsed.Diagnostics...)}, nil
}

func (s *Service) Bootstrap(request BootstrapRequest) (AdoptionResult, error) {
	return s.bootstrap(request, false)
}

func (s *Service) bootstrap(request BootstrapRequest, returnExisting bool) (AdoptionResult, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()

	current, state, err := s.loadOptionalDocumentLocked()
	if err != nil {
		return AdoptionResult{State: state}, err
	}
	if current != nil {
		if returnExisting {
			return AdoptionResult{Document: *current, State: state, Adopted: false, Diagnostics: []rootletinstance.Diagnostic{}}, nil
		}
		return AdoptionResult{Document: *current, State: state}, ErrAlreadyInitialized
	}
	if request.Source == BootstrapSourceRoot {
		s.manifestLock.Lock()
		defer s.manifestLock.Unlock()
	}

	data, sourceState, err := s.readBootstrapSourceLocked(request)
	if err != nil {
		return AdoptionResult{}, err
	}
	parsed := manifest.ParseInstance(data)
	if !parsed.Valid() {
		return AdoptionResult{Diagnostics: parsed.Diagnostics}, &InvalidManifestError{Diagnostics: parsed.Diagnostics}
	}
	local, err := s.buildAdoptedLocal(*parsed.Definition)
	if err != nil {
		return AdoptionResult{}, err
	}
	applyBootstrapJavaRuntime(&local, request.JavaRuntime)
	if s.beforeAdoptionVerification != nil {
		s.beforeAdoptionVerification()
	}
	verifiedLocal, err := s.buildAdoptedLocal(*parsed.Definition)
	if err != nil {
		return AdoptionResult{}, err
	}
	applyBootstrapJavaRuntime(&verifiedLocal, request.JavaRuntime)
	if !reflect.DeepEqual(local.Setup, verifiedLocal.Setup) {
		return AdoptionResult{}, &ConflictError{Path: s.manifestPath, Expected: sourceState, Current: sourceState, Cause: errors.New("declared setup input changed during adoption")}
	}
	if request.Source == BootstrapSourceRoot {
		_, currentSource, _, err := readRegularFile(s.manifestPath, false)
		if err != nil {
			return AdoptionResult{}, err
		}
		if !currentSource.Equal(sourceState) {
			return AdoptionResult{}, &ConflictError{Path: s.manifestPath, Expected: sourceState, Current: currentSource, Cause: errors.New("instance manifest changed during adoption")}
		}
	}
	document := Document{FormatVersion: FormatVersion, Definition: *parsed.Definition, Local: local}
	next, err := s.store.saveLocked(document, State{})
	if err != nil {
		return AdoptionResult{}, err
	}
	return AdoptionResult{Document: document, State: next, Adopted: true, Diagnostics: []rootletinstance.Diagnostic{}}, nil
}

func applyBootstrapJavaRuntime(local *rootletinstance.LocalState, runtimeID string) {
	if local.Java == nil {
		return
	}
	runtimeID = strings.TrimSpace(runtimeID)
	if runtimeID == "" {
		return
	}
	local.Java.Runtime = runtimeID
}

func (s *Service) Update(request UpdateRequest) (Document, State, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	current, state, err := s.store.loadLocked()
	if err != nil {
		return Document{}, state, err
	}
	if !state.Equal(request.Expected) {
		return Document{}, state, &ConflictError{Path: s.store.path, Expected: request.Expected, Current: state}
	}
	if !adoptionIdentityEqual(current.Definition, request.Definition) {
		return Document{}, state, ErrResetRequired
	} else if !localSetupUpdateAllowed(current.Local.Setup, request.Local.Setup) {
		return Document{}, state, ErrResetRequired
	}
	request.Local.Setup = current.Local.Setup
	document := Document{FormatVersion: FormatVersion, Definition: request.Definition, Local: request.Local}
	next, err := s.store.saveLocked(document, request.Expected)
	return document, next, err
}

func localSetupUpdateAllowed(current, requested rootletinstance.LocalSetup) bool {
	if reflect.DeepEqual(current, requested) {
		return true
	}
	if current.Mode != requested.Mode {
		return false
	}
	switch current.Mode {
	case rootletinstance.SetupManaged:
		return requested.Managed != nil && reflect.DeepEqual(*requested.Managed, rootletinstance.ManagedLocalState{}) && requested.Hook == nil && requested.External == nil
	case rootletinstance.SetupHook:
		return requested.Hook != nil && reflect.DeepEqual(*requested.Hook, rootletinstance.HookLocalState{}) && requested.Managed == nil && requested.External == nil
	case rootletinstance.SetupExternal:
		return requested.External != nil && reflect.DeepEqual(*requested.External, rootletinstance.ExternalLocalState{}) && requested.Managed == nil && requested.Hook == nil
	default:
		return false
	}
}

func (s *Service) CommitHookCompletion(expected State) (Document, State, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	document, state, err := s.store.loadLocked()
	if err != nil {
		return Document{}, state, err
	}
	if !state.Equal(expected) {
		return Document{}, state, &ConflictError{Path: s.store.path, Expected: expected, Current: state}
	}
	if document.Definition.Setup.Mode != rootletinstance.SetupHook || document.Local.Setup.Hook == nil {
		return Document{}, state, errors.New("Hook completion requires Hook setup authority")
	}
	fingerprint := document.Local.Setup.Hook.Fingerprint
	document.Local.Setup.Hook.CompletedFingerprint = &fingerprint
	next, err := s.store.saveLocked(document, expected)
	if err != nil {
		return Document{}, state, err
	}
	return document, next, nil
}

func (s *Service) LockProviderArtifact(expected State, candidate rootletinstance.ProviderArtifact) (rootletinstance.ProviderArtifact, State, bool, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	document, state, err := s.store.loadLocked()
	if err != nil {
		return rootletinstance.ProviderArtifact{}, state, false, err
	}
	if !state.Equal(expected) {
		return rootletinstance.ProviderArtifact{}, state, false, &ConflictError{Path: s.store.path, Expected: expected, Current: state}
	}
	managed := document.Local.Setup.Managed
	if document.Definition.Setup.Mode != rootletinstance.SetupManaged || managed == nil || managed.InstallerInput.Source != "provider" {
		return rootletinstance.ProviderArtifact{}, state, false, errors.New("provider artifact locking requires provider-backed managed setup")
	}
	if err := validateProviderArtifact(&candidate); err != nil {
		return rootletinstance.ProviderArtifact{}, state, false, err
	}
	if managed.InstallerInput.ProviderArtifact != nil {
		locked := *managed.InstallerInput.ProviderArtifact
		if !reflect.DeepEqual(locked, candidate) {
			return locked, state, true, ErrProviderArtifactConflict
		}
		return locked, state, true, nil
	}
	managed.InstallerInput.ProviderArtifact = &candidate
	next, err := s.store.saveLocked(document, expected)
	if err != nil {
		return rootletinstance.ProviderArtifact{}, state, false, err
	}
	return candidate, next, false, nil
}

func (s *Service) CommitManagedCompletion(expected State, launch rootletinstance.GeneratedLaunch) (Document, State, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	document, state, err := s.store.loadLocked()
	if err != nil {
		return Document{}, state, err
	}
	if !state.Equal(expected) {
		return Document{}, state, &ConflictError{Path: s.store.path, Expected: expected, Current: state}
	}
	managed := document.Local.Setup.Managed
	if document.Definition.Setup.Mode != rootletinstance.SetupManaged || managed == nil {
		return Document{}, state, errors.New("managed completion requires managed setup authority")
	}
	if managed.InstallerInput.Source == "provider" && managed.InstallerInput.ProviderArtifact == nil {
		return Document{}, state, errors.New("managed provider artifact must be locked before completion")
	}
	if managed.Completed {
		if managed.GeneratedLaunch == nil || !reflect.DeepEqual(*managed.GeneratedLaunch, launch) {
			return Document{}, state, ErrManagedCompletionConflict
		}
		return document, state, nil
	}
	managed.GeneratedLaunch = &launch
	managed.Completed = true
	next, err := s.store.saveLocked(document, expected)
	if err != nil {
		return Document{}, state, err
	}
	return document, next, nil
}

func (s *Service) ExportPreview() (ExportPreview, error) {
	document, localState, err := s.store.Load()
	if err != nil {
		return ExportPreview{}, err
	}
	content, err := manifest.ExportInstance(document.Definition)
	if err != nil {
		return ExportPreview{}, err
	}
	s.manifestLock.Lock()
	defer s.manifestLock.Unlock()
	_, destinationState, _, err := readRegularFile(s.manifestPath, true)
	if err != nil {
		return ExportPreview{}, err
	}
	return ExportPreview{Content: string(content), LocalState: localState, DestinationState: destinationState}, nil
}

func (s *Service) OverwriteExport(request ExportOverwriteRequest) (State, error) {
	if !request.ConfirmOverwrite {
		return State{}, ErrExportConfirmation
	}
	if err := validateExpectedState(request.ExpectedLocal, s.store.path); err != nil {
		return State{}, err
	}
	if err := validateExpectedState(request.ExpectedDestination, s.manifestPath); err != nil {
		return State{}, err
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	document, localState, err := s.store.loadLocked()
	if err != nil {
		return State{}, err
	}
	if !localState.Equal(request.ExpectedLocal) {
		return State{}, &ConflictError{Path: s.store.path, Expected: request.ExpectedLocal, Current: localState}
	}
	content, err := manifest.ExportInstance(document.Definition)
	if err != nil {
		return State{}, err
	}
	s.manifestLock.Lock()
	defer s.manifestLock.Unlock()
	_, destinationState, mode, err := readRegularFile(s.manifestPath, true)
	if err != nil {
		return State{}, err
	}
	if !destinationState.Equal(request.ExpectedDestination) {
		return State{}, &DestinationConflictError{Path: s.manifestPath, Expected: request.ExpectedDestination, Current: destinationState}
	}
	if err := s.replaceManifestLocked(content, request.ExpectedDestination, mode); err != nil {
		return State{}, err
	}
	return State{Exists: true, Revision: revision(content)}, nil
}

func (s *Service) buildAdoptedLocal(definition rootletinstance.Definition) (rootletinstance.LocalState, error) {
	local := rootletinstance.LocalState{Setup: rootletinstance.LocalSetup{Mode: definition.Setup.Mode}}
	if definition.Process.Family == rootletinstance.FamilyJava {
		local.Java = &rootletinstance.JavaLocalState{Runtime: "auto"}
	}
	switch definition.Setup.Mode {
	case rootletinstance.SetupExternal:
		local.Setup.External = &rootletinstance.ExternalLocalState{}
	case rootletinstance.SetupHook:
		if definition.Setup.Hook == nil {
			return rootletinstance.LocalState{}, errors.New("Hook setup definition is missing")
		}
		hook := definition.Setup.Hook
		localHook := &rootletinstance.HookLocalState{}
		if hook.Unix != nil {
			digest, err := s.digestAdoptionInput(*hook.Unix)
			if err != nil {
				return rootletinstance.LocalState{}, err
			}
			localHook.UnixSHA256 = &digest
		}
		if hook.Windows != nil {
			digest, err := s.digestAdoptionInput(*hook.Windows)
			if err != nil {
				return rootletinstance.LocalState{}, err
			}
			localHook.WindowsSHA256 = &digest
		}
		localHook.Fingerprint = hookFingerprint(*hook, localHook.UnixSHA256, localHook.WindowsSHA256)
		local.Setup.Hook = localHook
	case rootletinstance.SetupManaged:
		if definition.Setup.Managed == nil {
			return rootletinstance.LocalState{}, errors.New("managed setup definition is missing")
		}
		managed := &rootletinstance.ManagedLocalState{Completed: false}
		if definition.Setup.Managed.Installer != nil {
			digest, err := s.digestAdoptionInput(*definition.Setup.Managed.Installer)
			if err != nil {
				return rootletinstance.LocalState{}, err
			}
			path := *definition.Setup.Managed.Installer
			managed.InstallerInput = rootletinstance.InstallerInput{Source: "bundled", Path: &path, SHA256: &digest}
		} else {
			managed.InstallerInput = rootletinstance.InstallerInput{Source: "provider"}
		}
		local.Setup.Managed = managed
	default:
		return rootletinstance.LocalState{}, fmt.Errorf("unsupported setup mode %q", definition.Setup.Mode)
	}
	return local, nil
}

func (s *Service) digestAdoptionInput(relative string) (string, error) {
	path := filepath.Join(s.store.root, filepath.FromSlash(relative))
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", &PathError{Operation: "resolve adopted setup input", Path: path, Cause: err}
	}
	relativeCanonical, err := filepath.Rel(s.store.canonicalRoot, canonical)
	if err != nil || relativeCanonical == ".." || strings.HasPrefix(relativeCanonical, ".."+string(filepath.Separator)) {
		if err == nil {
			err = errors.New("setup input escapes the instance root")
		}
		return "", &PathError{Operation: "validate adopted setup input", Path: path, Cause: err}
	}
	data, _, _, err := readRegularFile(canonical, false)
	if err != nil {
		return "", err
	}
	currentCanonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", &PathError{Operation: "re-resolve adopted setup input", Path: path, Cause: err}
	}
	if currentCanonical != canonical {
		return "", &PathError{Operation: "verify adopted setup input", Path: path, Cause: errors.New("setup input changed while it was being read")}
	}
	digest := sha256.Sum256(data)
	return fmt.Sprintf("%x", digest), nil
}

func (s *Service) readBootstrapSourceLocked(request BootstrapRequest) ([]byte, State, error) {
	switch request.Source {
	case BootstrapSourceUpload:
		data := []byte(request.Content)
		return data, State{Exists: true, Revision: revision(data)}, nil
	case BootstrapSourceRoot:
		data, state, _, err := readRegularFile(s.manifestPath, false)
		if errors.Is(err, os.ErrNotExist) {
			return nil, state, ErrManifestNotFound
		}
		return data, state, err
	default:
		return nil, State{}, fmt.Errorf("unsupported bootstrap source %q", request.Source)
	}
}

func adoptionIdentityEqual(current, next rootletinstance.Definition) bool {
	return current.Kind == next.Kind && reflect.DeepEqual(current.Minecraft, next.Minecraft) && reflect.DeepEqual(current.Setup, next.Setup) && current.Process.Family == next.Process.Family
}

func (s *Service) loadOptionalDocumentLocked() (*Document, State, error) {
	document, state, err := s.store.loadLocked()
	if errors.Is(err, ErrNotFound) {
		return nil, state, nil
	}
	if err != nil {
		return nil, state, err
	}
	return &document, state, nil
}

func (s *Service) replaceManifestLocked(data []byte, expected State, mode os.FileMode) error {
	if mode == 0 {
		mode = 0o600
	}
	temporary, err := s.store.operations.createTemp(s.store.root, ".instance-*.toml")
	if err != nil {
		return &PathError{Operation: "create temporary export for", Path: s.manifestPath, Cause: err}
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(mode.Perm()); err != nil {
		temporary.Close()
		return &PathError{Operation: "set temporary export permissions for", Path: s.manifestPath, Cause: err}
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return &PathError{Operation: "write temporary export for", Path: s.manifestPath, Cause: err}
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return &PathError{Operation: "sync temporary export for", Path: s.manifestPath, Cause: err}
	}
	if err := temporary.Close(); err != nil {
		return &PathError{Operation: "close temporary export for", Path: s.manifestPath, Cause: err}
	}
	_, current, _, err := readRegularFile(s.manifestPath, true)
	if err != nil {
		return err
	}
	if !current.Equal(expected) {
		return &DestinationConflictError{Path: s.manifestPath, Expected: expected, Current: current}
	}
	if err := s.store.operations.replace(temporaryPath, s.manifestPath); err != nil {
		return &PathError{Operation: "replace", Path: s.manifestPath, Cause: err}
	}
	if err := s.store.operations.syncDirectory(s.store.root); err != nil {
		return &PathError{Operation: "sync instance root for", Path: s.manifestPath, Cause: err}
	}
	return nil
}

func readRegularFile(path string, missingAllowed bool) ([]byte, State, os.FileMode, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && missingAllowed {
		return nil, State{}, 0o600, nil
	}
	if err != nil {
		return nil, State{}, 0, &PathError{Operation: "inspect", Path: path, Cause: err}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, State{}, 0, &PathError{Operation: "inspect", Path: path, Cause: errors.New("symbolic links are not allowed")}
	}
	if !info.Mode().IsRegular() {
		return nil, State{}, 0, &PathError{Operation: "inspect", Path: path, Cause: errors.New("not a regular file")}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, State{}, 0, &PathError{Operation: "open", Path: path, Cause: err}
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil {
		return nil, State{}, 0, &PathError{Operation: "inspect opened file", Path: path, Cause: err}
	}
	if !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		return nil, State{}, 0, &PathError{Operation: "open", Path: path, Cause: errors.New("file changed while it was being opened")}
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, State{}, 0, &PathError{Operation: "read", Path: path, Cause: err}
	}
	return data, State{Exists: true, Revision: revision(data)}, info.Mode().Perm(), nil
}
