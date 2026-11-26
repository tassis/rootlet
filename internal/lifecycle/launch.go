package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tassis/rootlet/internal/provider"
	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
	rootletinstance "github.com/tassis/rootlet/internal/server"
)

type ResolvedLaunch struct {
	Spec     LaunchSpec
	Target   string
	Java     *runtimejava.Descriptor
	Warnings []string
}

type resolvedInstanceLaunch = ResolvedLaunch

type LaunchSpec = rootletinstance.LaunchSpec
type JavaRuntimeInventory = runtimejava.InventoryProvider
type JavaRuntimeInstaller = runtimejava.InstallerProvider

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
	path := filepath.Join(root, filepath.Clean(relative))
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

// ResolveLaunch resolves shared process/runtime data with optional game launch
// requirements. It does not start a process or install a runtime.
func ResolveLaunch(
	ctx context.Context,
	root string,
	definition rootletinstance.Definition,
	local rootletinstance.LocalState,
	goos string,
	provider JavaRuntimeInventory,
	game provider.LaunchProvider,
) (resolvedInstanceLaunch, error) {
	if definition.Setup.Mode == rootletinstance.SetupHook {
		if local.Setup.Hook == nil || local.Setup.Hook.CompletedFingerprint == nil || *local.Setup.Hook.CompletedFingerprint != local.Setup.Hook.Fingerprint {
			return resolvedInstanceLaunch{}, &SetupIncompleteError{Mode: rootletinstance.SetupHook}
		}
	}
	switch definition.Process.Family {
	case rootletinstance.FamilyJava:
		return resolveJavaDefinition(ctx, root, definition, local, goos, provider, game)
	case rootletinstance.FamilyScript:
		return resolveScriptDefinition(root, definition.Process, goos)
	case rootletinstance.FamilyExec:
		return resolveExecDefinition(root, definition.Process, goos)
	default:
		return resolvedInstanceLaunch{}, fmt.Errorf("unsupported process family %q", definition.Process.Family)
	}
}

func resolveJavaDefinition(
	ctx context.Context,
	root string,
	definition rootletinstance.Definition,
	local rootletinstance.LocalState,
	goos string,
	provider JavaRuntimeInventory,
	game provider.LaunchProvider,
) (resolvedInstanceLaunch, error) {
	process := definition.Process
	if process.Java == nil || local.Java == nil {
		return resolvedInstanceLaunch{}, errors.New("Java process configuration is incomplete")
	}
	if definition.Setup.Mode == rootletinstance.SetupManaged && (local.Setup.Managed == nil || !local.Setup.Managed.Completed || local.Setup.Managed.GeneratedLaunch == nil) {
		return resolvedInstanceLaunch{}, &SetupIncompleteError{Mode: rootletinstance.SetupManaged}
	}
	effectiveJava := *process.Java
	var providerMajor *int
	var err error
	if game != nil {
		providerMajor, err = game.JavaMajor(definition, local)
	}
	if err != nil {
		return resolvedInstanceLaunch{}, err
	}
	effectiveJava.MinimumVersion = runtimejava.EffectiveMajor(effectiveJava.MinimumVersion, providerMajor)
	selection, err := runtimejava.SelectRuntime(ctx, runtimejava.SelectionRequest{RuntimeID: local.Java.Runtime, MinimumVersion: effectiveJava.MinimumVersion}, provider)
	if err != nil {
		return resolvedInstanceLaunch{}, err
	}
	selected := selection.Runtime
	if definition.Setup.Mode == rootletinstance.SetupManaged && effectiveJava.MinimumVersion != nil && selected.Major < *effectiveJava.MinimumVersion {
		return resolvedInstanceLaunch{}, fmt.Errorf("Java runtime %q provides Java %d but managed launch requires Java %d or newer", selected.ID, selected.Major, *effectiveJava.MinimumVersion)
	}
	if providerMajor != nil && selected.Major < *providerMajor {
		return resolvedInstanceLaunch{}, fmt.Errorf("Java runtime %q provides Java %d but locked managed metadata requires Java %d or newer", selected.ID, selected.Major, *providerMajor)
	}
	java := &effectiveJava
	mode, jar, unixArgsFile, windowsArgsFile := java.Mode, java.Jar, java.UnixArgsFile, java.WindowsArgsFile
	if definition.Setup.Mode == rootletinstance.SetupManaged {
		generated := local.Setup.Managed.GeneratedLaunch
		mode, jar, unixArgsFile, windowsArgsFile = generated.Mode, generated.Jar, generated.UnixArgsFile, generated.WindowsArgsFile
	}
	var target string
	switch mode {
	case "jar":
		if jar == nil {
			return resolvedInstanceLaunch{}, errors.New("process.java.jar is required")
		}
		target = *jar
		if err := validateRootFile(root, filepath.FromSlash(target)); err != nil {
			return resolvedInstanceLaunch{}, fmt.Errorf("validate process.java.jar: %w", err)
		}
	case "argfile":
		if goos == "windows" {
			target = valueOfString(windowsArgsFile)
		} else {
			target = valueOfString(unixArgsFile)
		}
		if target == "" {
			return resolvedInstanceLaunch{}, &UnsupportedCapabilityError{Capability: "Java argument-file launch", Detail: fmt.Sprintf("process.java.%s_args_file is not declared for %s", platformName(goos), goos)}
		}
		if err := validateRootFile(root, filepath.FromSlash(target)); err != nil {
			return resolvedInstanceLaunch{}, fmt.Errorf("validate process.java argument file: %w", err)
		}
	default:
		return resolvedInstanceLaunch{}, fmt.Errorf("unsupported Java mode %q", mode)
	}
	effectiveJava.Mode = mode
	spec, err := runtimejava.BuildLaunch(runtimejava.LaunchRequest{Process: effectiveJava, Executable: selected.Executable, Root: root, Target: target})
	if err != nil {
		return resolvedInstanceLaunch{}, err
	}
	resolved := resolvedInstanceLaunch{
		Spec:   spec,
		Target: target,
		Java:   &selected,
	}
	if selection.Warning != "" {
		resolved.Warnings = []string{selection.Warning}
	}
	return resolved, nil
}

func resolveExecDefinition(root string, process rootletinstance.Process, goos string) (resolvedInstanceLaunch, error) {
	if process.Exec == nil {
		return resolvedInstanceLaunch{}, errors.New("process.exec is required")
	}
	command := process.Exec.Command
	if strings.Contains(command, "/") {
		portable := filepath.FromSlash(command)
		if err := validateRootFile(root, portable); err != nil {
			return resolvedInstanceLaunch{}, fmt.Errorf("validate process.exec.command: %w", err)
		}
		command = filepath.Join(root, portable)
		if goos != "windows" {
			info, err := os.Stat(command)
			if err != nil || info.Mode().Perm()&0o111 == 0 {
				return resolvedInstanceLaunch{}, fmt.Errorf("executable %q is not executable", process.Exec.Command)
			}
		}
	} else {
		resolved, err := exec.LookPath(command)
		if err != nil {
			return resolvedInstanceLaunch{}, fmt.Errorf("executable %q is unavailable", command)
		}
		command = resolved
	}
	return resolvedInstanceLaunch{
		Spec:   LaunchSpec{Command: command, Args: append([]string{}, process.Exec.Args...), Dir: root},
		Target: process.Exec.Command,
	}, nil
}

func valueOfString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
