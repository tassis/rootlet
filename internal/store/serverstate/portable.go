package serverstate

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"

	"github.com/tassis/rootlet/internal/packfile"
	rootletinstance "github.com/tassis/rootlet/internal/server"
)

type BootstrapSource string

const (
	BootstrapSourceRoot   BootstrapSource = "root"
	BootstrapSourceUpload BootstrapSource = "upload"
	BootstrapSourceGuided BootstrapSource = "guided"
)

var (
	ErrInvalidManifest     = errors.New("instance manifest is not valid")
	ErrManifestNotFound    = errors.New("instance manifest does not exist")
	ErrAlreadyInitialized  = errors.New("Rootlet instance configuration already exists")
	ErrDestinationConflict = errors.New("instance manifest destination changed since preview")
	ErrExportConfirmation  = errors.New("overwriting instance.toml requires confirmation")
)

type BootstrapRequest struct {
	Source      BootstrapSource             `json:"source"`
	Content     string                      `json:"content,omitempty"`
	JavaRuntime string                      `json:"javaRuntime,omitempty"`
	Definition  *rootletinstance.Definition `json:"-"`
	// Only reviewed root declarations carry this expected source revision.
	ManifestRevision string `json:"manifestRevision,omitempty"`
}

type ImportPreview struct {
	Source           BootstrapSource            `json:"source"`
	Definition       rootletinstance.Definition `json:"definition"`
	ManifestRevision *string                    `json:"manifestRevision"`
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

// Portable owns transactions spanning local authority and the optional pack file.
// Both locks remain private, including adoption-time setup byte verification.
type Portable struct {
	store                      *Store
	manifestPath               string
	manifestLock               *sync.Mutex
	beforeAdoptionVerification func()
}

func NewPortable(store *Store) *Portable {
	manifestPath := filepath.Join(store.root, packfile.InstanceFileName)
	lockKey := normalizedLockKey(filepath.Join(store.canonicalRoot, packfile.InstanceFileName), runtime.GOOS == "windows" || runtime.GOOS == "darwin")
	return &Portable{store: store, manifestPath: manifestPath, manifestLock: lockForPath(lockKey)}
}

func (s *Portable) EnsureAdopted() (AdoptionResult, error) {
	document, state, err := s.store.Load()
	if err != nil {
		return AdoptionResult{State: state}, err
	}
	return AdoptionResult{Document: document, State: state, Adopted: false, Diagnostics: []rootletinstance.Diagnostic{}}, nil
}

func (s *Portable) InspectManifest() (ManifestInspection, error) {
	s.manifestLock.Lock()
	defer s.manifestLock.Unlock()
	data, state, _, err := readRegularFile(s.manifestPath, false)
	if errors.Is(err, os.ErrNotExist) {
		return ManifestInspection{Diagnostics: []rootletinstance.Diagnostic{}}, nil
	}
	if err != nil {
		return ManifestInspection{}, err
	}
	parsed := packfile.ParseInstance(data, s.store.codecs)
	return ManifestInspection{Exists: state.Exists, Valid: parsed.Valid(), Diagnostics: append([]rootletinstance.Diagnostic{}, parsed.Diagnostics...)}, nil
}

// PreviewImport parses a declaration without creating local authority or
// preparing/verifying executable setup inputs. Create revalidates those inputs.
func (s *Portable) PreviewImport(request BootstrapRequest) (ImportPreview, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	current, _, err := s.loadOptionalDocumentLocked()
	if err != nil {
		return ImportPreview{}, err
	}
	if current != nil {
		return ImportPreview{}, ErrAlreadyInitialized
	}
	if request.Source == BootstrapSourceRoot {
		s.manifestLock.Lock()
		defer s.manifestLock.Unlock()
	}
	data, state, err := s.readBootstrapSourceLocked(request)
	if err != nil {
		return ImportPreview{}, err
	}
	parsed := packfile.ParseInstance(data, s.store.codecs)
	if !parsed.Valid() {
		return ImportPreview{}, &InvalidManifestError{Diagnostics: parsed.Diagnostics}
	}
	preview := ImportPreview{Source: request.Source, Definition: parsed.Definition.Definition()}
	if request.Source == BootstrapSourceRoot {
		preview.ManifestRevision = &state.Revision
	}
	return preview, nil
}

func (s *Portable) Bootstrap(request BootstrapRequest) (AdoptionResult, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()

	current, state, err := s.loadOptionalDocumentLocked()
	if err != nil {
		return AdoptionResult{State: state}, err
	}
	if current != nil {
		return AdoptionResult{Document: *current, State: state}, ErrAlreadyInitialized
	}
	if request.Source == BootstrapSourceRoot || request.ManifestRevision != "" {
		s.manifestLock.Lock()
		defer s.manifestLock.Unlock()
	}

	var definition rootletinstance.Definition
	var sourceState State
	if request.Source == BootstrapSourceGuided {
		if request.ManifestRevision != "" {
			_, sourceState, _, err = readRegularFile(s.manifestPath, false)
			expected := State{Exists: true, Revision: request.ManifestRevision}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return AdoptionResult{}, err
			}
			if !sourceState.Equal(expected) {
				return AdoptionResult{}, &ConflictError{Path: s.manifestPath, Expected: expected, Current: sourceState, Cause: errors.New("instance manifest changed since import preview")}
			}
		}
		if request.Definition == nil {
			return AdoptionResult{}, errors.New("guided definition is required")
		}
		definition, err = s.store.NormalizeDefinition(*request.Definition)
		if err != nil {
			return AdoptionResult{}, err
		}
	} else {
		data, state, sourceErr := s.readBootstrapSourceLocked(request)
		if sourceErr != nil {
			return AdoptionResult{}, sourceErr
		}
		sourceState = state
		parsed := packfile.ParseInstance(data, s.store.codecs)
		if !parsed.Valid() {
			return AdoptionResult{Diagnostics: parsed.Diagnostics}, &InvalidManifestError{Diagnostics: parsed.Diagnostics}
		}
		definition = parsed.Definition.Definition()
	}
	local, err := s.buildAdoptedLocal(definition)
	if err != nil {
		return AdoptionResult{}, err
	}
	applyBootstrapJavaRuntime(&local, request.JavaRuntime)
	if s.beforeAdoptionVerification != nil {
		s.beforeAdoptionVerification()
	}
	verifiedLocal, err := s.buildAdoptedLocal(definition)
	if err != nil {
		return AdoptionResult{}, err
	}
	applyBootstrapJavaRuntime(&verifiedLocal, request.JavaRuntime)
	if !reflect.DeepEqual(local, verifiedLocal) {
		return AdoptionResult{}, &ConflictError{Path: s.manifestPath, Expected: sourceState, Current: sourceState, Cause: errors.New("declared setup input changed during adoption")}
	}
	if request.Source == BootstrapSourceRoot || request.ManifestRevision != "" {
		_, currentSource, _, err := readRegularFile(s.manifestPath, false)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return AdoptionResult{}, err
		}
		if !currentSource.Equal(sourceState) {
			return AdoptionResult{}, &ConflictError{Path: s.manifestPath, Expected: sourceState, Current: currentSource, Cause: errors.New("instance manifest changed during adoption")}
		}
	}
	document := Document{FormatVersion: FormatVersion, Definition: definition, Local: local}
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

// UpdateDraft re-verifies adoption inputs without installing or cleaning files.
// Only this transaction may replace an unused identity; ordinary Save cannot.
func (s *Portable) UpdateDraft(definition rootletinstance.Definition, expected State, runtimeID string) (Document, State, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	current, state, err := s.store.loadLocked()
	if err != nil {
		return Document{}, state, err
	}
	if !state.Equal(expected) {
		return Document{}, state, &ConflictError{Path: s.store.path, Expected: expected, Current: state}
	}
	if current.Local.IdentityInUse() {
		return Document{}, state, rootletinstance.ErrIdentityImmutable
	}
	definition, err = s.store.NormalizeDefinition(definition)
	if err != nil {
		return Document{}, state, err
	}
	local, err := s.buildAdoptedLocal(definition)
	if err != nil {
		return Document{}, state, err
	}
	verified, err := s.buildAdoptedLocal(definition)
	if err != nil {
		return Document{}, state, err
	}
	if !reflect.DeepEqual(local, verified) {
		return Document{}, state, &ConflictError{Path: s.store.path, Expected: expected, Current: state, Cause: errors.New("setup inputs changed during draft update")}
	}
	applyBootstrapJavaRuntime(&local, runtimeID)
	document := Document{FormatVersion: FormatVersion, Definition: definition, Local: local}
	next, err := s.store.saveLocked(document, expected, true)
	return document, next, err
}

func (s *Portable) LockIdentity(expected State) (Document, State, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	document, state, err := s.store.loadLocked()
	if err != nil {
		return Document{}, state, err
	}
	if !state.Equal(expected) {
		return Document{}, state, &ConflictError{Path: s.store.path, Expected: expected, Current: state}
	}
	if document.Local.IdentityLocked {
		return document, state, nil
	}
	document.Local.IdentityLocked = true
	next, err := s.store.saveLocked(document, state)
	return document, next, err
}

// LaunchReservation records the boundary before a child can touch the root.
// Only a definite failure before execution can consume its private rollback.
type LaunchReservation struct {
	store  *Store
	before *Document
	state  State
}

func (s *Portable) ReserveLaunch(expected State) (*LaunchReservation, error) {
	before, state, err := s.store.Load()
	if err != nil {
		return nil, err
	}
	_, sealed, err := s.LockIdentity(expected)
	if err != nil {
		return nil, err
	}
	reservation := &LaunchReservation{store: s.store, state: sealed}
	if !before.Local.IdentityInUse() && state.Equal(expected) {
		reservation.before = &before
	}
	return reservation, nil
}

func (r *LaunchReservation) CancelUnexecuted() error {
	if r.before == nil {
		return nil
	}
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	data, state, mode, err := r.store.readCurrentLocked()
	if err != nil {
		return err
	}
	if !state.Equal(r.state) {
		return &ConflictError{Path: r.store.path, Expected: r.state, Current: state}
	}
	current, err := r.store.decodeDocument(data, r.store.path, state.Revision)
	if err != nil {
		return err
	}
	current.Local.IdentityLocked = r.before.Local.IdentityLocked
	if !reflect.DeepEqual(current, *r.before) {
		return rootletinstance.ErrIdentityImmutable
	}
	output, err := json.MarshalIndent(r.before, "", "  ")
	if err != nil {
		return err
	}
	if err := r.store.replaceLocked(append(output, '\n'), state, mode); err != nil {
		return err
	}
	r.before = nil
	return nil
}

func (s *Portable) ExportPreview() (ExportPreview, error) {
	document, localState, err := s.store.Load()
	if err != nil {
		return ExportPreview{}, err
	}
	content, err := packfile.ExportInstance(document.Definition, s.store.codecs)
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

func (s *Portable) OverwriteExport(request ExportOverwriteRequest) (State, error) {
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
	content, err := packfile.ExportInstance(document.Definition, s.store.codecs)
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

func (s *Portable) buildAdoptedLocal(definition rootletinstance.Definition) (rootletinstance.LocalState, error) {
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
	default:
		return rootletinstance.LocalState{}, fmt.Errorf("unsupported setup mode %q", definition.Setup.Mode)
	}
	codec, err := s.store.Codec(definition.Kind)
	if err != nil {
		return local, err
	}
	input, err := rootletinstance.NewDefinitionSnapshot(definition.ProviderDefinition(), []string{"process.stop"})
	if err != nil {
		return local, err
	}
	requirements, err := codec.AdoptionInputs(input)
	if err != nil {
		return local, err
	}
	verified := make([]rootletinstance.VerifiedInput, 0, len(requirements))
	for _, requirement := range requirements {
		if !rootletinstance.CanonicalPath(requirement.Path) {
			return local, errors.New("invalid provider adoption input path")
		}
		digest, err := s.digestAdoptionInput(requirement.Path)
		if err != nil {
			return local, err
		}
		verified = append(verified, rootletinstance.VerifiedInput{Path: requirement.Path, SHA256: digest})
	}
	providerLocal, err := codec.InitializeLocal(input, verified)
	if err != nil {
		return local, err
	}
	data, err := json.Marshal(providerLocal)
	if err != nil {
		return local, err
	}
	var owned rootletinstance.ProviderLocalState
	if err := json.Unmarshal(data, &owned); err != nil {
		return local, err
	}
	if err := codec.ValidateLocal(input, string(data)); err != nil {
		return local, err
	}
	if definition.Setup.Mode != rootletinstance.SetupManaged && owned.Managed != nil {
		return local, errors.New("provider supplied inactive managed state")
	}
	local.Setup.Managed, local.ProviderState = owned.Managed, owned.Data
	return local, nil
}

func (s *Portable) digestAdoptionInput(relative string) (string, error) {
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

func (s *Portable) readBootstrapSourceLocked(request BootstrapRequest) ([]byte, State, error) {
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

func (s *Portable) loadOptionalDocumentLocked() (*Document, State, error) {
	document, state, err := s.store.loadLocked()
	if errors.Is(err, ErrNotFound) {
		return nil, state, nil
	}
	if err != nil {
		return nil, state, err
	}
	return &document, state, nil
}

func (s *Portable) replaceManifestLocked(data []byte, expected State, mode os.FileMode) error {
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
	after, err := file.Stat()
	if err != nil || !sameStoreFileState(openedInfo, after) {
		return nil, State{}, 0, &PathError{Operation: "read", Path: path, Cause: errors.New("file changed while it was read")}
	}
	current, err := os.Lstat(path)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !sameStoreFileState(after, current) {
		return nil, State{}, 0, &PathError{Operation: "read", Path: path, Cause: errors.New("file changed while it was read")}
	}
	return data, State{Exists: true, Revision: revision(data)}, info.Mode().Perm(), nil
}
