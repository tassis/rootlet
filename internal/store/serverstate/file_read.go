package serverstate

import (
	"errors"
	"io"
	"os"
)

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
	data, err := readOpenedRegularFile(path, file, openedInfo)
	if err != nil {
		return nil, State{}, 0, err
	}
	return data, State{Exists: true, Revision: revision(data)}, info.Mode().Perm(), nil
}

// readOpenedRegularFile shares the byte-read and post-read identity checks only.
// Callers retain their own directory/open validation, error semantics, locking,
// handle lifetime, permissions and revision construction.
func readOpenedRegularFile(path string, file *os.File, opened os.FileInfo) ([]byte, error) {
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, &PathError{Operation: "read", Path: path, Cause: err}
	}
	after, err := file.Stat()
	if err != nil || !sameStoreFileState(opened, after) {
		return nil, &PathError{Operation: "read", Path: path, Cause: errors.New("file changed while it was read")}
	}
	current, err := os.Lstat(path)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !sameStoreFileState(after, current) {
		return nil, &PathError{Operation: "read", Path: path, Cause: errors.New("file changed while it was read")}
	}
	return data, nil
}

func sameStoreFileState(left, right os.FileInfo) bool {
	return os.SameFile(left, right) && left.Size() == right.Size() && left.ModTime() == right.ModTime()
}
