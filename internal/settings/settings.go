package settings

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	directoryName        = ".rootlet"
	fileName             = "settings.json"
	defaultJavaDirectory = ".rootlet/java"
)

var ErrConflict = errors.New("Rootlet settings changed since they were loaded; reload before saving")

type ValidationError struct {
	message string
}

func (e *ValidationError) Error() string {
	return e.message
}

type JavaSettings struct {
	ManagedDirectory          string `json:"managedDirectory"`
	EffectiveManagedDirectory string `json:"effectiveManagedDirectory"`
	UsesDefault               bool   `json:"usesDefault"`
}

type Document struct {
	Java              JavaSettings `json:"java"`
	Revision          string       `json:"revision"`
	ConfigurationPath string       `json:"configurationPath"`
}

type storedJavaSettings struct {
	ManagedDirectory string `json:"managedDirectory,omitempty"`
}

type storedDocument struct {
	Java storedJavaSettings `json:"java"`
}

type Store struct {
	mu            sync.Mutex
	root          string
	canonicalRoot string
	path          string
}

func New(root string) (*Store, error) {
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve instance root: %w", err)
	}
	info, err := os.Stat(absoluteRoot)
	if err != nil {
		return nil, fmt.Errorf("inspect instance root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("instance root is not a directory: %s", absoluteRoot)
	}
	canonicalRoot, err := filepath.EvalSymlinks(absoluteRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve canonical instance root: %w", err)
	}
	return &Store{
		root:          absoluteRoot,
		canonicalRoot: filepath.Clean(canonicalRoot),
		path:          filepath.Join(absoluteRoot, directoryName, fileName),
	}, nil
}

func (s *Store) Load() (Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, data, err := s.loadLocked()
	if err != nil {
		return Document{}, err
	}
	return s.document(stored, revision(data))
}

// Update returns the committed Revision even if the post-write projection fails.
// On error, no other Document fields are valid; callers must not display it as
// a successful settings response.
func (s *Store) Update(managedDirectory, expectedRevision string) (Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	normalized, err := normalizeManagedDirectory(managedDirectory)
	if err != nil {
		return Document{}, err
	}
	if _, err := s.resolveManagedDirectory(normalized); err != nil {
		return Document{}, err
	}

	current, data, err := s.loadLocked()
	if err != nil {
		return Document{}, err
	}
	if revision(data) != expectedRevision {
		return Document{}, ErrConflict
	}
	current.Java.ManagedDirectory = normalized

	output, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return Document{}, fmt.Errorf("encode %s: %w", fileName, err)
	}
	output = append(output, '\n')
	if _, err := decode(output); err != nil {
		return Document{}, fmt.Errorf("validate updated %s: %w", fileName, err)
	}
	if err := s.replaceLocked(output); err != nil {
		return Document{}, err
	}
	return s.committedDocument(current, revision(output))
}

func (s *Store) committedDocument(current storedDocument, committedRevision string) (Document, error) {
	document, err := s.document(current, committedRevision)
	if err != nil {
		return Document{Revision: committedRevision}, err
	}
	return document, nil
}

func (s *Store) loadLocked() (storedDocument, []byte, error) {
	info, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return storedDocument{}, nil, nil
	}
	if err != nil {
		return storedDocument{}, nil, fmt.Errorf("inspect %s: %w", fileName, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return storedDocument{}, nil, fmt.Errorf("%s must not be a symbolic link", fileName)
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return storedDocument{}, nil, fmt.Errorf("read %s: %w", fileName, err)
	}
	stored, err := decode(data)
	return stored, data, err
}

func (s *Store) replaceLocked(data []byte) error {
	directory := filepath.Dir(s.path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create Rootlet settings directory: %w", err)
	}
	mode := os.FileMode(0o600)
	if info, err := os.Lstat(s.path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s must not be a symbolic link", fileName)
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect %s: %w", fileName, err)
	}

	temporary, err := os.CreateTemp(directory, ".settings-*.json")
	if err != nil {
		return fmt.Errorf("create temporary %s: %w", fileName, err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(mode); err != nil {
		temporary.Close()
		return fmt.Errorf("set temporary %s permissions: %w", fileName, err)
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write temporary %s: %w", fileName, err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("sync temporary %s: %w", fileName, err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary %s: %w", fileName, err)
	}
	if err := os.Rename(temporaryPath, s.path); err != nil {
		return fmt.Errorf("replace %s: %w", fileName, err)
	}
	return nil
}

func (s *Store) document(stored storedDocument, revision string) (Document, error) {
	managedDirectory := stored.Java.ManagedDirectory
	effectiveDirectory, err := s.resolveManagedDirectory(managedDirectory)
	if err != nil {
		return Document{}, err
	}
	return Document{
		Java: JavaSettings{
			ManagedDirectory:          managedDirectory,
			EffectiveManagedDirectory: effectiveDirectory,
			UsesDefault:               managedDirectory == "",
		},
		Revision:          revision,
		ConfigurationPath: s.path,
	}, nil
}

func (s *Store) resolveManagedDirectory(value string) (string, error) {
	if value == "" {
		value = defaultJavaDirectory
	}
	if filepath.IsAbs(value) {
		effective := filepath.Clean(value)
		return effective, validateManagedDirectoryType(effective)
	}
	effective := filepath.Clean(filepath.Join(s.root, filepath.FromSlash(value)))
	existing := effective
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", validationError("inspect managed Java directory: %v", err)
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", validationError("managed Java directory has no existing ancestor")
		}
		existing = parent
	}
	canonicalExisting, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", validationError("resolve managed Java directory: %v", err)
	}
	relative, err := filepath.Rel(s.canonicalRoot, canonicalExisting)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", validationError("managed Java directory must stay inside the instance root")
	}
	if err := validateManagedDirectoryType(effective); err != nil {
		return "", err
	}
	return effective, nil
}

func validateManagedDirectoryType(directory string) error {
	if info, err := os.Stat(directory); err == nil && !info.IsDir() {
		return validationError("managed Java directory points to a file: %s", directory)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return validationError("inspect managed Java directory: %v", err)
	}
	return nil
}

func decode(data []byte) (storedDocument, error) {
	var stored storedDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&stored); err != nil {
		return storedDocument{}, fmt.Errorf("parse %s: %w", fileName, err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return storedDocument{}, fmt.Errorf("parse %s: multiple JSON values", fileName)
	}
	normalized, err := normalizeManagedDirectory(stored.Java.ManagedDirectory)
	if err != nil {
		return storedDocument{}, fmt.Errorf("parse %s: %w", fileName, err)
	}
	stored.Java.ManagedDirectory = normalized
	return stored, nil
}

func normalizeManagedDirectory(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if strings.IndexByte(value, 0) >= 0 {
		return "", validationError("managed Java directory cannot contain null bytes")
	}
	cleaned := filepath.Clean(filepath.FromSlash(value))
	if filepath.IsAbs(cleaned) {
		return cleaned, nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", validationError("managed Java directory must stay inside the instance root")
	}
	return filepath.ToSlash(cleaned), nil
}

func revision(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func validationError(format string, args ...any) error {
	return &ValidationError{message: fmt.Sprintf(format, args...)}
}
