package manifest

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const FileName = "rootlet.toml"
const SchemaVersion = 1

var (
	ErrNotFound = errors.New("rootlet.toml does not exist")
	ErrConflict = errors.New("rootlet.toml changed since it was loaded; reload before saving")
)

type Service struct {
	Name    string `toml:"name,omitempty"`
	Version string `toml:"version,omitempty"`
	Type    string `toml:"type"`
}

type Document struct {
	SchemaVersion int     `toml:"schema_version"`
	Service       Service `toml:"service"`

	launch   toml.Primitive
	metadata toml.MetaData
}

type envelope struct {
	SchemaVersion int            `toml:"schema_version"`
	Service       Service        `toml:"service"`
	Launch        toml.Primitive `toml:"launch"`
}

type writableEnvelope struct {
	SchemaVersion int     `toml:"schema_version"`
	Service       Service `toml:"service"`
	Launch        any     `toml:"launch"`
}

func Load(root string) (Document, error) {
	document, _, err := LoadWithRevision(root)
	return document, err
}

func LoadWithRevision(root string) (Document, string, error) {
	path := filepath.Join(root, FileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Document{}, revision(nil), ErrNotFound
	}
	if err != nil {
		return Document{}, "", fmt.Errorf("read %s: %w", FileName, err)
	}
	document, err := decode(data)
	return document, revision(data), err
}

func decode(data []byte) (Document, error) {
	var decoded envelope
	metadata, err := toml.Decode(string(data), &decoded)
	if err != nil {
		return Document{}, fmt.Errorf("parse %s: %w", FileName, err)
	}
	for _, key := range metadata.Undecoded() {
		if key[0] != "launch" {
			return Document{}, fmt.Errorf("unsupported manifest field: %s", key.String())
		}
	}
	document := Document{
		SchemaVersion: decoded.SchemaVersion,
		Service:       decoded.Service,
		launch:        decoded.Launch,
		metadata:      metadata,
	}
	if err := document.validateEnvelope(); err != nil {
		return Document{}, err
	}
	return document, nil
}

func ReplaceConfiguration(root, expectedRevision string, service Service, launch any) (Document, string, error) {
	path := filepath.Join(root, FileName)
	info, err := os.Lstat(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return Document{}, "", fmt.Errorf("inspect %s: %w", FileName, err)
	}
	if !missing && info.Mode()&os.ModeSymlink != 0 {
		return Document{}, "", fmt.Errorf("%s must not be a symbolic link", FileName)
	}
	current := []byte(nil)
	document := Document{SchemaVersion: SchemaVersion, Service: service}
	mode := os.FileMode(0o600)
	if !missing {
		current, err = os.ReadFile(path)
		if err != nil {
			return Document{}, "", fmt.Errorf("read %s: %w", FileName, err)
		}
		document, err = decode(current)
		if err != nil {
			return Document{}, "", err
		}
		mode = info.Mode().Perm()
	}
	if revision(current) != expectedRevision {
		return Document{}, "", ErrConflict
	}

	var output bytes.Buffer
	if err := toml.NewEncoder(&output).Encode(writableEnvelope{
		SchemaVersion: document.SchemaVersion,
		Service:       service,
		Launch:        launch,
	}); err != nil {
		return Document{}, "", fmt.Errorf("encode %s: %w", FileName, err)
	}
	next, err := decode(output.Bytes())
	if err != nil {
		return Document{}, "", fmt.Errorf("validate updated %s: %w", FileName, err)
	}

	temporary, err := os.CreateTemp(root, ".rootlet-*.toml")
	if err != nil {
		return Document{}, "", fmt.Errorf("create temporary %s: %w", FileName, err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(mode); err != nil {
		temporary.Close()
		return Document{}, "", fmt.Errorf("set temporary %s permissions: %w", FileName, err)
	}
	if _, err := temporary.Write(output.Bytes()); err != nil {
		temporary.Close()
		return Document{}, "", fmt.Errorf("write temporary %s: %w", FileName, err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return Document{}, "", fmt.Errorf("sync temporary %s: %w", FileName, err)
	}
	if err := temporary.Close(); err != nil {
		return Document{}, "", fmt.Errorf("close temporary %s: %w", FileName, err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return Document{}, "", fmt.Errorf("replace %s: %w", FileName, err)
	}
	return next, revision(output.Bytes()), nil
}

func (d *Document) DecodeLaunch(target any) error {
	if err := d.metadata.PrimitiveDecode(d.launch, target); err != nil {
		return fmt.Errorf("decode launch settings: %w", err)
	}
	if undecoded := d.metadata.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, key := range undecoded {
			keys = append(keys, key.String())
		}
		return fmt.Errorf("unsupported manifest field: %s", strings.Join(keys, ", "))
	}
	return nil
}

func (d Document) validateEnvelope() error {
	if d.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported rootlet.toml schema_version %d; expected %d", d.SchemaVersion, SchemaVersion)
	}
	if strings.TrimSpace(d.Service.Type) == "" {
		return errors.New("rootlet.toml service.type is required")
	}
	return nil
}

func revision(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
