package minecraft

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	runtimejava "github.com/tassis/rootlet/internal/java"
)

const DriverID = "minecraft-java"

type LaunchSpec struct {
	Command string
	Args    []string
	Dir     string
}

type JavaRuntimeInventory interface {
	LocalInventory(context.Context) (runtimejava.Inventory, error)
}

type JavaRuntimeInstaller interface {
	Install(context.Context, int) (runtimejava.Descriptor, error)
}

func validateRelativeLaunchPath(relative string) error {
	clean := filepath.Clean(relative)
	if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return errors.New("path must name a file inside the managed root")
	}
	return nil
}

func validateRootFile(root, relative string) error {
	if err := validateRelativeLaunchPath(relative); err != nil {
		return err
	}
	clean := filepath.Clean(relative)
	path := filepath.Join(root, clean)
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("file %q is unavailable: %w", relative, err)
	}
	if info.IsDir() {
		return fmt.Errorf("path %q is a directory", relative)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("resolve managed root: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("resolve file %q: %w", relative, err)
	}
	contained, err := filepath.Rel(realRoot, realPath)
	if err != nil || contained == ".." || strings.HasPrefix(contained, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path %q resolves outside the managed root", relative)
	}
	return nil
}

func platformName(goos string) string {
	if goos == "windows" {
		return "windows"
	}
	return "unix"
}
