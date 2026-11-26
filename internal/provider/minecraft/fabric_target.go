package minecraft

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	ownedprocess "github.com/tassis/rootlet/internal/process"
	managedprovider "github.com/tassis/rootlet/internal/provider/minecraft/managed"
)

type stagedSetupInput = ownedprocess.StagedInput

const preparationStagingDirectory = ownedprocess.StagingDirectory

func stageFabricLaunchClosure(ctx context.Context, root string, closure managedprovider.FabricLaunch, snapshot managedprovider.FabricSnapshot) (stagedSetupInput, error) {
	if err := ctx.Err(); err != nil {
		return stagedSetupInput{}, err
	}
	rootHandle, err := os.OpenRoot(root)
	if err != nil {
		return stagedSetupInput{}, fmt.Errorf("open Instance root: %w", err)
	}
	defer rootHandle.Close()
	if err := rootHandle.MkdirAll(filepath.FromSlash(preparationStagingDirectory), 0o700); err != nil {
		return stagedSetupInput{}, fmt.Errorf("create private setup staging directory: %w", err)
	}
	stagingInfo, err := rootHandle.Lstat(filepath.FromSlash(preparationStagingDirectory))
	if err != nil || !stagingInfo.IsDir() || stagingInfo.Mode()&os.ModeSymlink != 0 {
		return stagedSetupInput{}, errors.New("private setup staging path is not a real directory")
	}
	if err := rootHandle.Chmod(filepath.FromSlash(preparationStagingDirectory), 0o700); err != nil {
		return stagedSetupInput{}, fmt.Errorf("secure private setup staging directory: %w", err)
	}
	name, err := ownedprocess.RandomStagingName("fabric-", "")
	if err != nil {
		return stagedSetupInput{}, err
	}
	stagedRoot := filepath.Join(filepath.FromSlash(preparationStagingDirectory), name)
	if err := rootHandle.Mkdir(stagedRoot, 0o700); err != nil {
		return stagedSetupInput{}, fmt.Errorf("create private Fabric staging root: %w", err)
	}
	absoluteRoot := filepath.Join(root, stagedRoot)
	cleanup := func() error { return os.RemoveAll(absoluteRoot) }
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			_ = cleanup()
		}
	}()
	files := append([]string{closure.Launcher, closure.Server}, closure.ClassPath...)
	for _, portable := range files {
		if err := copyFabricClosureFile(ctx, rootHandle, portable, filepath.Join(stagedRoot, filepath.FromSlash(portable))); err != nil {
			return stagedSetupInput{}, err
		}
	}
	launcher := filepath.Join(absoluteRoot, filepath.FromSlash(closure.Launcher))
	stagedClosure, err := managedprovider.InspectFabricLaunch(absoluteRoot, snapshot)
	if err != nil {
		return stagedSetupInput{}, fmt.Errorf("validate staged Fabric closure: %w", err)
	}
	if stagedClosure.Fingerprint != closure.Fingerprint {
		return stagedSetupInput{}, errors.New("staged Fabric closure fingerprint differs from the validated source")
	}
	cleanupOnError = false
	return stagedSetupInput{Path: launcher, Cleanup: cleanup}, nil
}

func copyFabricClosureFile(ctx context.Context, root *os.Root, sourcePortable, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sourcePath := filepath.FromSlash(sourcePortable)
	pathParts := strings.Split(filepath.ToSlash(sourcePath), "/")
	prefix := ""
	for _, part := range pathParts[:len(pathParts)-1] {
		prefix = filepath.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("Fabric closure input %q has an unsafe parent directory", sourcePortable)
		}
	}
	declared, err := root.Lstat(sourcePath)
	if err != nil || declared.Mode()&os.ModeSymlink != 0 || !declared.Mode().IsRegular() {
		return fmt.Errorf("Fabric closure input %q must be a regular file and not a final symlink", sourcePortable)
	}
	source, err := root.Open(sourcePath)
	if err != nil {
		return fmt.Errorf("open Fabric closure input %q: %w", sourcePortable, err)
	}
	defer source.Close()
	opened, err := source.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(declared, opened) {
		return fmt.Errorf("Fabric closure input %q changed while it was opened", sourcePortable)
	}
	current, err := root.Lstat(sourcePath)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(opened, current) {
		return fmt.Errorf("Fabric closure input %q changed while it was opened", sourcePortable)
	}
	if err := root.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return fmt.Errorf("create Fabric closure directory: %w", err)
	}
	target, err := root.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create staged Fabric closure input: %w", err)
	}
	_, copyErr := ownedprocess.CopyContext(ctx, target, source)
	syncErr := target.Sync()
	closeErr := target.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil {
		return errors.Join(copyErr, syncErr, closeErr)
	}
	return nil
}
