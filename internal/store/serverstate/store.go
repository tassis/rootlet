package serverstate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/tassis/rootlet/internal/packfile"
	rootletinstance "github.com/tassis/rootlet/internal/server"
)

const (
	DirectoryName = ".rootlet"
	FileName      = "instance.json"
	FormatVersion = 2
)

var (
	ErrNotFound      = errors.New("Rootlet instance configuration does not exist")
	ErrConflict      = errors.New("Rootlet instance configuration state changed; reload before saving")
	runtimeIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*:[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

type Document struct {
	FormatVersion int                        `json:"formatVersion"`
	Definition    rootletinstance.Definition `json:"definition"`
	Local         rootletinstance.LocalState `json:"local"`
}

type State struct {
	Exists   bool   `json:"exists"`
	Revision string `json:"revision,omitempty"`
}

func (s State) Equal(other State) bool {
	return s.Exists == other.Exists && s.Revision == other.Revision
}

type NotFoundError struct {
	Path string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("%s: %v", e.Path, ErrNotFound)
}

func (e *NotFoundError) Unwrap() error {
	return ErrNotFound
}

type ConflictError struct {
	Path     string
	Expected State
	Current  State
	Cause    error
}

func (e *ConflictError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v: %v", e.Path, ErrConflict, e.Cause)
	}
	return fmt.Sprintf("%s: %v", e.Path, ErrConflict)
}

func (e *ConflictError) Unwrap() error {
	return ErrConflict
}

type InvalidDocumentError struct {
	Path     string
	Revision string
	Cause    error
}

func (e *InvalidDocumentError) Error() string {
	return fmt.Sprintf("invalid Rootlet instance configuration %s: %v", e.Path, e.Cause)
}

func (e *InvalidDocumentError) Unwrap() error {
	return e.Cause
}

type UnsupportedVersionError struct {
	Path     string
	Revision string
	Version  int
}

func (e *UnsupportedVersionError) Error() string {
	return fmt.Sprintf("unsupported Rootlet instance configuration formatVersion %d in %s", e.Version, e.Path)
}

type PathError struct {
	Operation string
	Path      string
	Cause     error
}

func (e *PathError) Error() string {
	return fmt.Sprintf("%s %s: %v", e.Operation, e.Path, e.Cause)
}

func (e *PathError) Unwrap() error {
	return e.Cause
}

type Store struct {
	mu            *sync.Mutex
	root          string
	canonicalRoot string
	directory     string
	path          string
	operations    fileOperations
	codecs        rootletinstance.CodecLookup
}

var storeLocks sync.Map

type temporaryFile interface {
	Name() string
	Chmod(os.FileMode) error
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

type fileOperations struct {
	createTemp    func(string, string) (temporaryFile, error)
	replace       func(string, string) error
	syncDirectory func(string) error
}

func defaultFileOperations() fileOperations {
	return fileOperations{
		createTemp: func(directory, pattern string) (temporaryFile, error) {
			return os.CreateTemp(directory, pattern)
		},
		replace:       replaceFile,
		syncDirectory: syncDirectory,
	}
}

func New(root string, lookups ...rootletinstance.CodecLookup) (*Store, error) {
	lookup := rootletinstance.GenericCodecs
	if len(lookups) > 1 {
		return nil, errors.New("exactly one codec lookup may be supplied")
	}
	if len(lookups) > 0 {
		lookup = lookups[0]
	}
	if lookup == nil {
		return nil, errors.New("codec lookup is required")
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, &PathError{Operation: "resolve instance root for", Path: filepath.Join(root, DirectoryName, FileName), Cause: err}
	}
	configurationPath := filepath.Join(absoluteRoot, DirectoryName, FileName)
	info, err := os.Stat(absoluteRoot)
	if err != nil {
		return nil, &PathError{Operation: "inspect instance root " + absoluteRoot + " for", Path: configurationPath, Cause: err}
	}
	if !info.IsDir() {
		return nil, &PathError{Operation: "inspect instance root " + absoluteRoot + " for", Path: configurationPath, Cause: errors.New("not a directory")}
	}
	canonicalRoot, err := filepath.EvalSymlinks(absoluteRoot)
	if err != nil {
		return nil, &PathError{Operation: "resolve instance root " + absoluteRoot + " for", Path: configurationPath, Cause: err}
	}
	directory := filepath.Join(absoluteRoot, DirectoryName)
	lockKey := normalizedLockKey(filepath.Join(filepath.Clean(canonicalRoot), DirectoryName, FileName), runtime.GOOS == "windows" || runtime.GOOS == "darwin")
	return &Store{
		mu:            lockForPath(lockKey),
		root:          absoluteRoot,
		canonicalRoot: filepath.Clean(canonicalRoot),
		directory:     directory,
		path:          configurationPath,
		operations:    defaultFileOperations(),
		codecs:        lookup,
	}, nil
}

func (s *Store) Path() string {
	return s.path
}

func (s *Store) Load() (Document, State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *Store) loadLocked() (Document, State, error) {
	data, state, _, err := s.readCurrentLocked()
	if err != nil {
		return Document{}, state, err
	}
	if !state.Exists {
		return Document{}, state, &NotFoundError{Path: s.path}
	}
	document, err := s.decodeDocument(data, s.path, state.Revision)
	if err != nil {
		return Document{}, state, err
	}
	return document, state, nil
}

func (s *Store) Save(document Document, expected State) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(document, expected)
}

func (s *Store) saveLocked(document Document, expected State, replaceUnused ...bool) (State, error) {
	if err := validateExpectedState(expected, s.path); err != nil {
		return State{}, err
	}
	definition, err := s.NormalizeDefinition(document.Definition)
	if err != nil {
		return State{}, &InvalidDocumentError{Path: s.path, Cause: err}
	}
	document.Definition = definition
	if err := s.validateDocument(document, s.path, ""); err != nil {
		return State{}, err
	}
	output, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return State{}, &InvalidDocumentError{Path: s.path, Cause: fmt.Errorf("encode document: %w", err)}
	}
	output = append(output, '\n')
	if _, err := s.decodeDocument(output, s.path, revision(output)); err != nil {
		return State{}, err
	}

	data, current, mode, err := s.readCurrentLocked()
	if err != nil {
		return State{}, err
	}
	if !current.Equal(expected) {
		return State{}, &ConflictError{Path: s.path, Expected: expected, Current: current}
	}
	if current.Exists {
		previous, err := s.decodeDocument(data, s.path, current.Revision)
		if err != nil {
			return State{}, err
		}
		if previous.Local.IdentityInUse() && !document.Local.IdentityInUse() {
			return State{}, rootletinstance.ErrIdentityImmutable
		}
		replacing := len(replaceUnused) == 1 && replaceUnused[0]
		if replacing && (previous.Local.IdentityInUse() || document.Local.IdentityInUse()) {
			return State{}, rootletinstance.ErrIdentityImmutable
		}
		if !replacing {
			validate := s.ValidateUpdate
			if previous.Local.IdentityInUse() {
				validate = s.ValidateUsedUpdate
			}
			if err := validate(previous.Definition, document.Definition); err != nil {
				return State{}, err
			}
			codec, err := s.Codec(previous.Definition.Kind)
			if err != nil {
				return State{}, err
			}
			input, err := rootletinstance.NewDefinitionSnapshot(document.Definition.ProviderDefinition(), []string{"process.stop"})
			if err != nil {
				return State{}, err
			}
			before, _ := json.Marshal(rootletinstance.ProviderLocalState{Managed: previous.Local.Setup.Managed, Data: previous.Local.ProviderState})
			after, _ := json.Marshal(rootletinstance.ProviderLocalState{Managed: document.Local.Setup.Managed, Data: document.Local.ProviderState})
			if err := codec.ValidateTransition(input, string(before), string(after)); err != nil {
				return State{}, err
			}
		}
	}
	if err := s.replaceLocked(output, expected, mode); err != nil {
		return State{}, err
	}
	return State{Exists: true, Revision: revision(output)}, nil
}

func (s *Store) readCurrentLocked() ([]byte, State, os.FileMode, error) {
	directoryExists, err := s.inspectDirectoryLocked(false)
	if err != nil {
		return nil, State{}, 0, err
	}
	if !directoryExists {
		return nil, State{}, 0o600, nil
	}
	info, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, State{}, 0o600, nil
	}
	if err != nil {
		return nil, State{}, 0, &PathError{Operation: "inspect", Path: s.path, Cause: err}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, State{}, 0, &PathError{Operation: "inspect", Path: s.path, Cause: errors.New("symbolic links are not allowed")}
	}
	if !info.Mode().IsRegular() {
		return nil, State{}, 0, &PathError{Operation: "inspect", Path: s.path, Cause: errors.New("not a regular file")}
	}
	file, err := os.Open(s.path)
	if err != nil {
		return nil, State{}, 0, &PathError{Operation: "read", Path: s.path, Cause: err}
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, State{}, 0, &PathError{Operation: "read", Path: s.path, Cause: errors.New("file changed while it was opened")}
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, State{}, 0, &PathError{Operation: "read", Path: s.path, Cause: err}
	}
	openedAfter, err := file.Stat()
	if err != nil || !sameStoreFileState(opened, openedAfter) {
		return nil, State{}, 0, &PathError{Operation: "read", Path: s.path, Cause: errors.New("file changed while it was read")}
	}
	current, err := os.Lstat(s.path)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !sameStoreFileState(openedAfter, current) {
		return nil, State{}, 0, &PathError{Operation: "read", Path: s.path, Cause: errors.New("file changed while it was read")}
	}
	return data, State{Exists: true, Revision: revision(data)}, info.Mode().Perm(), nil
}

func sameStoreFileState(left, right os.FileInfo) bool {
	return os.SameFile(left, right) && left.Size() == right.Size() && left.ModTime() == right.ModTime()
}

func (s *Store) replaceLocked(data []byte, expected State, mode os.FileMode) error {
	if _, err := s.inspectDirectoryLocked(true); err != nil {
		return err
	}
	temporary, err := s.operations.createTemp(s.directory, ".instance-*.json")
	if err != nil {
		return &PathError{Operation: "create temporary file in " + s.directory + " for", Path: s.path, Cause: err}
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(mode.Perm()); err != nil {
		temporary.Close()
		return &PathError{Operation: "set permissions on temporary file " + temporaryPath + " for", Path: s.path, Cause: err}
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return &PathError{Operation: "write temporary file " + temporaryPath + " for", Path: s.path, Cause: err}
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return &PathError{Operation: "sync temporary file " + temporaryPath + " for", Path: s.path, Cause: err}
	}
	if err := temporary.Close(); err != nil {
		return &PathError{Operation: "close temporary file " + temporaryPath + " for", Path: s.path, Cause: err}
	}

	_, current, _, err := s.readCurrentLocked()
	if err != nil {
		return err
	}
	if !current.Equal(expected) {
		return &ConflictError{Path: s.path, Expected: expected, Current: current}
	}
	if err := s.operations.replace(temporaryPath, s.path); err != nil {
		return &PathError{Operation: "replace", Path: s.path, Cause: err}
	}
	if err := s.operations.syncDirectory(s.directory); err != nil {
		return &PathError{Operation: "sync Rootlet directory " + s.directory + " for", Path: s.path, Cause: err}
	}
	return nil
}

func (s *Store) inspectDirectoryLocked(create bool) (bool, error) {
	info, err := os.Lstat(s.directory)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return false, nil
		}
		if err := os.Mkdir(s.directory, 0o700); err != nil {
			return false, &PathError{Operation: "create Rootlet directory " + s.directory + " for", Path: s.path, Cause: err}
		}
		if err := s.operations.syncDirectory(s.root); err != nil {
			return false, &PathError{Operation: "sync instance root " + s.root + " for", Path: s.path, Cause: err}
		}
		info, err = os.Lstat(s.directory)
	}
	if err != nil {
		return false, &PathError{Operation: "inspect Rootlet directory " + s.directory + " for", Path: s.path, Cause: err}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, &PathError{Operation: "inspect Rootlet directory " + s.directory + " for", Path: s.path, Cause: errors.New("symbolic links are not allowed")}
	}
	if !info.IsDir() {
		return false, &PathError{Operation: "inspect Rootlet directory " + s.directory + " for", Path: s.path, Cause: errors.New("not a directory")}
	}
	canonicalDirectory, err := filepath.EvalSymlinks(s.directory)
	if err != nil {
		return false, &PathError{Operation: "resolve Rootlet directory " + s.directory + " for", Path: s.path, Cause: err}
	}
	relative, err := filepath.Rel(s.canonicalRoot, canonicalDirectory)
	if err != nil || relative != DirectoryName {
		if err == nil {
			err = errors.New("directory is not the expected child of the instance root")
		}
		return false, &PathError{Operation: "validate Rootlet directory " + s.directory + " for", Path: s.path, Cause: err}
	}
	return true, nil
}

func validateExpectedState(state State, path string) error {
	if state.Exists && state.Revision == "" {
		return &ConflictError{Path: path, Expected: state, Cause: errors.New("existing state requires a revision")}
	}
	if !state.Exists && state.Revision != "" {
		return &ConflictError{Path: path, Expected: state, Cause: errors.New("missing state cannot have a revision")}
	}
	return nil
}

func (s *Store) decodeDocument(data []byte, path, contentRevision string) (Document, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return Document{}, &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
	}
	if envelope == nil {
		return Document{}, &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: errors.New("document must be an object")}
	}
	rawVersion, exists := envelope["formatVersion"]
	if !exists {
		return Document{}, &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: errors.New("formatVersion is required")}
	}
	formatVersion, err := decodeFormatVersion(rawVersion)
	if err != nil {
		return Document{}, &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
	}
	switch formatVersion {
	case FormatVersion:
		var document Document
		if err := decodeStrictJSON(data, &document); err != nil {
			return Document{}, &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
		}
		if err := validateCompleteShape(data, document); err != nil {
			return Document{}, &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
		}
		if err := s.validateDocument(document, path, contentRevision); err != nil {
			return Document{}, err
		}
		return document, nil
	default:
		return Document{}, &UnsupportedVersionError{Path: path, Revision: contentRevision, Version: formatVersion}
	}
}

func decodeStrictJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("parse JSON: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("parse JSON: multiple values")
		}
		return fmt.Errorf("parse JSON: %w", err)
	}
	return nil
}

func decodeFormatVersion(data []byte) (int, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return 0, fmt.Errorf("formatVersion must be an integer: %w", err)
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, errors.New("formatVersion must be a non-null integer")
	}
	parsed, err := strconv.Atoi(number.String())
	if err != nil {
		return 0, fmt.Errorf("formatVersion must be an integer: %w", err)
	}
	return parsed, nil
}

func (s *Store) validateDocument(document Document, path, contentRevision string) error {
	if document.FormatVersion != FormatVersion {
		return &UnsupportedVersionError{Path: path, Revision: contentRevision, Version: document.FormatVersion}
	}
	definition, err := s.NormalizeDefinition(document.Definition)
	if err != nil {
		return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: fmt.Errorf("definition: %w", err)}
	}
	var actual, canonical bytes.Buffer
	if err := json.Compact(&actual, document.Definition.Config); err != nil {
		return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
	}
	if err := json.Compact(&canonical, definition.Config); err != nil {
		return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
	}
	if !bytes.Equal(actual.Bytes(), canonical.Bytes()) {
		return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: errors.New("provider configuration is not canonical")}
	}
	switch document.Definition.Process.Family {
	case rootletinstance.FamilyJava:
		if document.Local.Java == nil || !validRuntimeID(document.Local.Java.Runtime) {
			return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: errors.New("local.java.runtime must be auto or a Rootlet runtime-selection ID")}
		}
	case rootletinstance.FamilyScript, rootletinstance.FamilyExec:
		if document.Local.Java != nil {
			return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: errors.New("local.java must be null for a non-Java process")}
		}
	}
	if err := validateLocalSetup(document.Definition, document.Local); err != nil {
		return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
	}
	codec, err := s.Codec(document.Definition.Kind)
	if err != nil {
		return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
	}
	input, err := rootletinstance.NewDefinitionSnapshot(document.Definition.ProviderDefinition(), []string{"process.stop"})
	if err != nil {
		return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
	}
	providerLocal, _ := json.Marshal(rootletinstance.ProviderLocalState{Managed: document.Local.Setup.Managed, Data: document.Local.ProviderState})
	if err := codec.ValidateLocal(input, string(providerLocal)); err != nil {
		return &InvalidDocumentError{Path: path, Revision: contentRevision, Cause: err}
	}
	return nil
}

func (s *Store) Codec(kind string) (rootletinstance.KindCodec, error) {
	codec, ok := s.codecs(kind)
	if !ok || codec == nil {
		return nil, errors.New("unsupported provider kind")
	}
	return codec, nil
}

func (s *Store) NormalizeDefinition(definition rootletinstance.Definition) (rootletinstance.Definition, error) {
	codec, err := s.Codec(definition.Kind)
	if err != nil {
		return definition, err
	}
	input, err := rootletinstance.NewDefinitionSnapshot(definition.ProviderDefinition(), []string{"process.stop"})
	if err != nil {
		return definition, err
	}
	normalized, diagnostics := codec.Normalize(input)
	if !reflect.DeepEqual(normalized.DefinitionEnvelope, definition.ProviderDefinition().DefinitionEnvelope) {
		diagnostics = append(diagnostics, rootletinstance.Diagnostic{Severity: rootletinstance.SeverityError, Code: "invalid-provider-result", Path: "$", Message: "Provider changed common configuration."})
	}
	diagnostics = append(diagnostics, rootletinstance.ValidateEnvelope(normalized.DefinitionEnvelope)...)
	if len(diagnostics) > 0 {
		return definition, &packfile.InstanceValidationError{Diagnostics: diagnostics}
	}
	return normalized.Definition(), nil
}

func (s *Store) ValidateUpdate(current, next rootletinstance.Definition) error {
	if current.Kind != next.Kind || !reflect.DeepEqual(current.Setup, next.Setup) {
		return rootletinstance.ErrIdentityImmutable
	}
	codec, err := s.Codec(current.Kind)
	if err != nil {
		return err
	}
	before, err := rootletinstance.NewDefinitionSnapshot(current.ProviderDefinition(), []string{"process.stop"})
	if err != nil {
		return err
	}
	after, err := rootletinstance.NewDefinitionSnapshot(next.ProviderDefinition(), []string{"process.stop"})
	if err != nil {
		return err
	}
	if err := codec.ValidateUpdate(before, after); err != nil {
		if errors.Is(err, rootletinstance.ErrIdentityImmutable) {
			return err
		}
		return &InvalidDocumentError{Path: s.path, Cause: err}
	}
	return nil
}

// After use, the executable/script/JAR target is identity as well. Runtime
// requirements, memory, arguments and stop policy remain ordinary parameters.
func (s *Store) ValidateUsedUpdate(current, next rootletinstance.Definition) error {
	if err := s.ValidateUpdate(current, next); err != nil {
		return err
	}
	identity := func(p rootletinstance.Process) rootletinstance.Process {
		p.Stop = rootletinstance.StopPolicy{}
		if p.Java != nil {
			copy := *p.Java
			copy.MinimumVersion, copy.InitialHeap, copy.MaximumHeap, copy.JVMArgs, copy.Args = nil, nil, nil, nil, nil
			p.Java = &copy
		}
		if p.Script != nil {
			copy := *p.Script
			copy.Args = nil
			p.Script = &copy
		}
		if p.Exec != nil {
			copy := *p.Exec
			copy.Args = nil
			p.Exec = &copy
		}
		return p
	}
	if !reflect.DeepEqual(identity(current.Process), identity(next.Process)) {
		return rootletinstance.ErrIdentityImmutable
	}
	return nil
}

func validateCompleteShape(data []byte, document Document) error {
	root, err := rawObject(data, "document")
	if err != nil {
		return err
	}
	if err := requireKeys(root, "document", "formatVersion", "definition", "local"); err != nil {
		return err
	}
	definition, err := childObject(root, "definition", "definition")
	if err != nil {
		return err
	}
	if err := requireKeys(definition, "definition", "name", "kind", "config", "setup", "process"); err != nil {
		return err
	}
	if _, err := childObject(definition, "config", "definition.config"); err != nil {
		return err
	}
	setup, err := childObject(definition, "setup", "definition.setup")
	if err != nil {
		return err
	}
	if err := requireKeys(setup, "definition.setup", "mode"); err != nil {
		return err
	}
	if err := validateDefinitionSetupShape(setup, document.Definition.Setup); err != nil {
		return err
	}
	process, err := childObject(definition, "process", "definition.process")
	if err != nil {
		return err
	}
	if err := requireKeys(process, "definition.process", "family", "stop"); err != nil {
		return err
	}
	for _, family := range []string{"java", "script", "exec"} {
		_, present := process[family]
		if family == document.Definition.Process.Family {
			if !present {
				return fmt.Errorf("definition.process.%s is required", family)
			}
		} else if present {
			return fmt.Errorf("definition.process.%s is inactive and must be omitted", family)
		}
	}
	switch document.Definition.Process.Family {
	case rootletinstance.FamilyJava:
		java, err := childObject(process, "java", "definition.process.java")
		if err != nil {
			return err
		}
		keys := []string{"minimumVersion", "initialHeap", "maximumHeap", "jvmArgs", "args"}
		if document.Definition.Setup.Mode != rootletinstance.SetupManaged {
			keys = append(keys, "mode", "jar", "unixArgsFile", "windowsArgsFile")
		}
		if err := requireKeys(java, "definition.process.java", keys...); err != nil {
			return err
		}
		if document.Definition.Setup.Mode == rootletinstance.SetupManaged {
			for _, key := range []string{"mode", "jar", "unixArgsFile", "windowsArgsFile"} {
				if _, present := java[key]; present {
					return fmt.Errorf("definition.process.java.%s must be omitted for managed setup", key)
				}
			}
		}
	case rootletinstance.FamilyScript:
		script, err := childObject(process, "script", "definition.process.script")
		if err != nil {
			return err
		}
		if err := requireKeys(script, "definition.process.script", "unix", "windows", "args"); err != nil {
			return err
		}
	case rootletinstance.FamilyExec:
		execProcess, err := childObject(process, "exec", "definition.process.exec")
		if err != nil {
			return err
		}
		if err := requireKeys(execProcess, "definition.process.exec", "command", "args"); err != nil {
			return err
		}
	}
	stop, err := childObject(process, "stop", "definition.process.stop")
	if err != nil {
		return err
	}
	if err := requireKeys(stop, "definition.process.stop", "method", "command", "timeoutSeconds"); err != nil {
		return err
	}
	local, err := childObject(root, "local", "local")
	if err != nil {
		return err
	}
	if err := requireKeys(local, "local", "identityLocked", "java", "setup", "providerState"); err != nil {
		return err
	}
	if bytes.Equal(bytes.TrimSpace(local["identityLocked"]), []byte("null")) {
		return errors.New("local.identityLocked must be a boolean")
	}
	localSetup, err := childObject(local, "setup", "local.setup")
	if err != nil {
		return err
	}
	if err := requireKeys(localSetup, "local.setup", "mode"); err != nil {
		return err
	}
	return validateLocalSetupShape(localSetup, document.Local.Setup)
}

func validateDefinitionSetupShape(raw map[string]json.RawMessage, setup rootletinstance.Setup) error {
	for _, mode := range []string{rootletinstance.SetupManaged, rootletinstance.SetupHook, rootletinstance.SetupExternal} {
		_, present := raw[mode]
		if mode == setup.Mode {
			if !present {
				return fmt.Errorf("definition.setup.%s is required", mode)
			}
		} else if present {
			return fmt.Errorf("definition.setup.%s is inactive and must be omitted", mode)
		}
	}
	switch setup.Mode {
	case rootletinstance.SetupManaged:
		managed, err := childObject(raw, "managed", "definition.setup.managed")
		if err != nil {
			return err
		}
		return requireKeys(managed, "definition.setup.managed", "installer")
	case rootletinstance.SetupHook:
		hook, err := childObject(raw, "hook", "definition.setup.hook")
		if err != nil {
			return err
		}
		return requireKeys(hook, "definition.setup.hook", "unix", "windows", "args", "timeoutSeconds")
	case rootletinstance.SetupExternal:
		external, err := childObject(raw, "external", "definition.setup.external")
		if err != nil {
			return err
		}
		if len(external) != 0 {
			return errors.New("definition.setup.external must be an empty object")
		}
		return nil
	default:
		return fmt.Errorf("definition.setup.mode %q is not supported", setup.Mode)
	}
}

func validateLocalSetupShape(raw map[string]json.RawMessage, setup rootletinstance.LocalSetup) error {
	for _, mode := range []string{rootletinstance.SetupManaged, rootletinstance.SetupHook, rootletinstance.SetupExternal} {
		_, present := raw[mode]
		if mode == setup.Mode {
			if !present {
				return fmt.Errorf("local.setup.%s is required", mode)
			}
		} else if present {
			return fmt.Errorf("local.setup.%s is inactive and must be omitted", mode)
		}
	}
	switch setup.Mode {
	case rootletinstance.SetupManaged:
		managed, err := childObject(raw, "managed", "local.setup.managed")
		if err != nil {
			return err
		}
		if err := requireKeys(managed, "local.setup.managed", "installerInput", "generatedLaunch", "completed"); err != nil {
			return err
		}
		installer, err := childObject(managed, "installerInput", "local.setup.managed.installerInput")
		if err != nil {
			return err
		}
		if err := requireKeys(installer, "local.setup.managed.installerInput", "source", "path", "sha256", "providerArtifact"); err != nil {
			return err
		}
		if raw := installer["providerArtifact"]; !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			artifact, err := rawObject(raw, "local.setup.managed.installerInput.providerArtifact")
			if err != nil {
				return err
			}
			if err := requireKeys(artifact, "local.setup.managed.installerInput.providerArtifact", "id", "url", "integrity"); err != nil {
				return err
			}
			integrity, err := childObject(artifact, "integrity", "local.setup.managed.installerInput.providerArtifact.integrity")
			if err != nil {
				return err
			}
			if err := requireKeys(integrity, "local.setup.managed.installerInput.providerArtifact.integrity", "algorithm", "value"); err != nil {
				return err
			}
		}
		if raw := managed["generatedLaunch"]; !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			generated, err := rawObject(raw, "local.setup.managed.generatedLaunch")
			if err != nil {
				return err
			}
			return requireKeys(generated, "local.setup.managed.generatedLaunch", "mode", "jar", "unixArgsFile", "windowsArgsFile")
		}
		return nil
	case rootletinstance.SetupHook:
		hook, err := childObject(raw, "hook", "local.setup.hook")
		if err != nil {
			return err
		}
		return requireKeys(hook, "local.setup.hook", "fingerprint", "unixSha256", "windowsSha256", "completedFingerprint")
	case rootletinstance.SetupExternal:
		external, err := childObject(raw, "external", "local.setup.external")
		if err != nil {
			return err
		}
		if len(external) != 0 {
			return errors.New("local.setup.external must be an empty object")
		}
		return nil
	default:
		return fmt.Errorf("local.setup.mode %q is not supported", setup.Mode)
	}
}

func validateLocalSetup(definition rootletinstance.Definition, local rootletinstance.LocalState) error {
	if local.Setup.Mode != definition.Setup.Mode {
		return errors.New("local.setup.mode must match definition.setup.mode")
	}
	active := 0
	if local.Setup.Managed != nil {
		active++
	}
	if local.Setup.Hook != nil {
		active++
	}
	if local.Setup.External != nil {
		active++
	}
	if active != 1 {
		return errors.New("local.setup must contain exactly one active mode object")
	}
	switch local.Setup.Mode {
	case rootletinstance.SetupManaged:
		if local.Setup.Managed == nil || definition.Setup.Managed == nil {
			return errors.New("local.setup.managed is required for managed setup")
		}
		return validateManagedLocal(definition.Setup.Managed, local.Setup.Managed)
	case rootletinstance.SetupHook:
		if local.Setup.Hook == nil || definition.Setup.Hook == nil {
			return errors.New("local.setup.hook is required for Hook setup")
		}
		return validateHookLocal(definition.Setup.Hook, local.Setup.Hook)
	case rootletinstance.SetupExternal:
		if local.Setup.External == nil || definition.Setup.External == nil {
			return errors.New("local.setup.external is required for external setup")
		}
		return nil
	default:
		return fmt.Errorf("local.setup.mode %q is not supported", local.Setup.Mode)
	}
}

func validateManagedLocal(definition *rootletinstance.ManagedSetup, local *rootletinstance.ManagedLocalState) error {
	input := local.InstallerInput
	if definition.Installer != nil {
		if input.Source != "bundled" || input.Path == nil || *input.Path != *definition.Installer || !validDigest(input.SHA256, 32) || input.ProviderArtifact != nil {
			return errors.New("bundled installer local input does not match the adopted installer")
		}
	} else {
		if input.Source != "provider" || input.Path != nil || input.SHA256 != nil {
			return errors.New("provider installer local input must omit bundled path and digest")
		}
		if input.ProviderArtifact != nil {
			if err := validateProviderArtifact(input.ProviderArtifact); err != nil {
				return err
			}
		}
	}
	if local.Completed != (local.GeneratedLaunch != nil) {
		return errors.New("managed completion and generated launch must change together")
	}
	if local.GeneratedLaunch != nil {
		if err := validateGeneratedLaunch(local.GeneratedLaunch); err != nil {
			return err
		}
	}
	return nil
}

func validateHookLocal(definition *rootletinstance.HookSetup, local *rootletinstance.HookLocalState) error {
	if !validDigest(&local.Fingerprint, 32) {
		return errors.New("local.setup.hook.fingerprint must be a SHA-256 digest")
	}
	if (definition.Unix == nil) != (local.UnixSHA256 == nil) || (definition.Windows == nil) != (local.WindowsSHA256 == nil) {
		return errors.New("Hook platform digests must match declared platform targets")
	}
	if local.UnixSHA256 != nil && !validDigest(local.UnixSHA256, 32) {
		return errors.New("local.setup.hook.unixSha256 must be a SHA-256 digest")
	}
	if local.WindowsSHA256 != nil && !validDigest(local.WindowsSHA256, 32) {
		return errors.New("local.setup.hook.windowsSha256 must be a SHA-256 digest")
	}
	if expected := hookFingerprint(*definition, local.UnixSHA256, local.WindowsSHA256); local.Fingerprint != expected {
		return errors.New("local.setup.hook.fingerprint does not match the adopted Hook declaration and platform digests")
	}
	if local.CompletedFingerprint != nil && *local.CompletedFingerprint != local.Fingerprint {
		return errors.New("completed Hook fingerprint must equal the adopted fingerprint")
	}
	return nil
}

func validRuntimeID(value string) bool {
	return value == "auto" || runtimeIDPattern.MatchString(value)
}

func validateProviderArtifact(artifact *rootletinstance.ProviderArtifact) error {
	return rootletinstance.ValidateProviderArtifact(*artifact)
}

func validateGeneratedLaunch(launch *rootletinstance.GeneratedLaunch) error {
	switch launch.Mode {
	case rootletinstance.JavaModeJar:
		if launch.Jar == nil || launch.UnixArgsFile != nil || launch.WindowsArgsFile != nil {
			return errors.New("generated jar launch requires only jar")
		}
		if err := validateLocalRelativePath(*launch.Jar); err != nil {
			return fmt.Errorf("generated jar path: %w", err)
		}
	case rootletinstance.JavaModeArgfile:
		if launch.Jar != nil || (launch.UnixArgsFile == nil && launch.WindowsArgsFile == nil) {
			return errors.New("generated argfile launch requires platform argument files and no jar")
		}
		for name, path := range map[string]*string{"Unix": launch.UnixArgsFile, "Windows": launch.WindowsArgsFile} {
			if path != nil {
				if err := validateLocalRelativePath(*path); err != nil {
					return fmt.Errorf("generated %s argument-file path: %w", name, err)
				}
			}
		}
	default:
		return errors.New("generated launch mode must be jar or argfile")
	}
	return nil
}

func validateLocalRelativePath(value string) error {
	if !utf8.ValidString(value) || value == "" {
		return errors.New("path must be non-empty valid UTF-8")
	}
	if strings.HasPrefix(value, "/") || (len(value) >= 2 && ((value[0] >= 'A' && value[0] <= 'Z') || (value[0] >= 'a' && value[0] <= 'z')) && value[1] == ':') {
		return errors.New("path must be relative to the instance root")
	}
	if strings.Contains(value, "\\") || strings.HasSuffix(value, "/") || strings.Contains(value, "//") {
		return errors.New("path must use canonical forward slashes")
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return errors.New("path must not contain empty, dot, or parent segments")
		}
	}
	return nil
}

func validDigest(value *string, size int) bool {
	if value == nil || len(*value) != size*2 || strings.ToLower(*value) != *value {
		return false
	}
	decoded, err := hex.DecodeString(*value)
	return err == nil && len(decoded) == size
}

func rawObject(data []byte, path string) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, fmt.Errorf("%s must be an object: %w", path, err)
	}
	if object == nil {
		return nil, fmt.Errorf("%s must be an object", path)
	}
	return object, nil
}

func childObject(parent map[string]json.RawMessage, key, path string) (map[string]json.RawMessage, error) {
	raw, exists := parent[key]
	if !exists {
		return nil, fmt.Errorf("%s is required", path)
	}
	return rawObject(raw, path)
}

func requireKeys(object map[string]json.RawMessage, path string, keys ...string) error {
	for _, key := range keys {
		if _, exists := object[key]; !exists {
			return fmt.Errorf("%s.%s is required", path, key)
		}
	}
	return nil
}

func revision(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func normalizedLockKey(path string, caseInsensitive bool) string {
	path = filepath.Clean(path)
	if caseInsensitive {
		return strings.ToLower(path)
	}
	return path
}

func lockForPath(path string) *sync.Mutex {
	lock, _ := storeLocks.LoadOrStore(path, &sync.Mutex{})
	return lock.(*sync.Mutex)
}
