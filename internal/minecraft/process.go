package minecraft

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	runtimejava "github.com/tassis/rootlet/internal/java"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
)

type resolvedInstanceLaunch struct {
	Spec     LaunchSpec
	Target   string
	Java     *runtimejava.Descriptor
	Warnings []string
}

func resolveInstanceDefinitionWithInventoryForOS(
	ctx context.Context,
	root string,
	definition rootletinstance.Definition,
	local rootletinstance.LocalState,
	goos string,
	provider JavaRuntimeInventory,
) (resolvedInstanceLaunch, error) {
	if definition.Setup.Mode == rootletinstance.SetupHook {
		if local.Setup.Hook == nil || local.Setup.Hook.CompletedFingerprint == nil || *local.Setup.Hook.CompletedFingerprint != local.Setup.Hook.Fingerprint {
			return resolvedInstanceLaunch{}, &SetupIncompleteError{Mode: rootletinstance.SetupHook}
		}
	}
	switch definition.Process.Family {
	case rootletinstance.FamilyJava:
		return resolveJavaDefinition(ctx, root, definition, local, goos, provider)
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
) (resolvedInstanceLaunch, error) {
	process := definition.Process
	if process.Java == nil || local.Java == nil {
		return resolvedInstanceLaunch{}, errors.New("Java process configuration is incomplete")
	}
	if definition.Setup.Mode == rootletinstance.SetupManaged && (local.Setup.Managed == nil || !local.Setup.Managed.Completed || local.Setup.Managed.GeneratedLaunch == nil) {
		return resolvedInstanceLaunch{}, &SetupIncompleteError{Mode: rootletinstance.SetupManaged}
	}
	effectiveJava := *process.Java
	providerMajor, err := lockedManagedJavaMajor(definition, local)
	if err != nil {
		return resolvedInstanceLaunch{}, err
	}
	effectiveJava.MinimumVersion = effectiveJavaMajor(effectiveJava.MinimumVersion, providerMajor)
	selected, warning, err := resolveDefinitionJavaRuntime(ctx, effectiveJava, *local.Java, provider)
	if err != nil {
		return resolvedInstanceLaunch{}, err
	}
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
	args := append([]string{}, java.JVMArgs...)
	if java.InitialHeap != nil {
		args = append(args, "-Xms"+*java.InitialHeap)
	}
	if java.MaximumHeap != nil {
		args = append(args, "-Xmx"+*java.MaximumHeap)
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
		args = append(args, "-jar", filepath.Join(root, filepath.FromSlash(target)))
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
		args = append(args, "@"+filepath.Join(root, filepath.FromSlash(target)))
	default:
		return resolvedInstanceLaunch{}, fmt.Errorf("unsupported Java mode %q", mode)
	}
	args = append(args, java.Args...)
	resolved := resolvedInstanceLaunch{
		Spec:   LaunchSpec{Command: selected.Executable, Args: args, Dir: root},
		Target: target,
		Java:   &selected,
	}
	if warning != "" {
		resolved.Warnings = []string{warning}
	}
	return resolved, nil
}

func effectiveJavaMajor(declared, provider *int) *int {
	if declared == nil && provider == nil {
		return nil
	}
	major := 0
	if declared != nil {
		major = *declared
	}
	if provider != nil && *provider > major {
		major = *provider
	}
	return &major
}

func hasExactJavaRuntime(inventory runtimejava.Inventory, major int) bool {
	for _, candidate := range inventory.Runtimes {
		if candidate.Valid && candidate.Major == major && (candidate.Source == runtimejava.SourceManaged || candidate.Source == runtimejava.SourceSystem) {
			return true
		}
	}
	return false
}

func lockedManagedJavaMajor(definition rootletinstance.Definition, local rootletinstance.LocalState) (*int, error) {
	if definition.Setup.Mode != rootletinstance.SetupManaged || definition.Minecraft == nil || local.Setup.Managed == nil || local.Setup.Managed.InstallerInput.ProviderArtifact == nil {
		return nil, nil
	}
	adapter, supported := managedprovider.AdapterFor(definition.Minecraft.Platform)
	if !supported {
		return nil, nil
	}
	platformVersion := ""
	if definition.Minecraft.PlatformVersion != nil {
		platformVersion = *definition.Minecraft.PlatformVersion
	}
	providerMajor, err := adapter.LockedJavaMajor(*local.Setup.Managed.InstallerInput.ProviderArtifact, managedprovider.ResolveRequest{
		MinecraftVersion: definition.Minecraft.Version,
		PlatformVersion:  platformVersion,
	})
	if err != nil {
		return nil, fmt.Errorf("read locked %s Java requirement: %w", definition.Minecraft.Platform, err)
	}
	return providerMajor, nil
}

func resolveDefinitionJavaRuntime(ctx context.Context, java rootletinstance.JavaProcess, local rootletinstance.JavaLocalState, provider JavaRuntimeInventory) (runtimejava.Descriptor, string, error) {
	if provider == nil {
		return runtimejava.Descriptor{}, "", errors.New("Java runtime inventory is not configured")
	}
	inventory, err := provider.LocalInventory(ctx)
	if err != nil {
		return runtimejava.Descriptor{}, "", fmt.Errorf("discover local Java runtimes: %w", err)
	}
	minimum := 0
	if java.MinimumVersion != nil {
		minimum = *java.MinimumVersion
	}
	runtimeID := strings.TrimSpace(local.Runtime)
	if runtimeID == "" {
		return runtimejava.Descriptor{}, "", errors.New("local.java.runtime is required")
	}
	if runtimeID != "auto" {
		for _, candidate := range inventory.Runtimes {
			if candidate.ID != runtimeID {
				continue
			}
			if !candidate.Valid {
				return runtimejava.Descriptor{}, "", fmt.Errorf("Java runtime %q is not ready: %s", candidate.ID, firstNonEmpty(candidate.Error, "the runtime failed validation"))
			}
			warning := ""
			if minimum > 0 && candidate.Major < minimum {
				warning = fmt.Sprintf("Java runtime %q provides Java %d below the recommended minimum Java %d", candidate.ID, candidate.Major, minimum)
			} else if minimum > 0 && candidate.Major > minimum {
				warning = fmt.Sprintf("Java runtime %q provides Java %d instead of the declared Java %d; verify server compatibility", candidate.ID, candidate.Major, minimum)
			}
			return candidate, warning, nil
		}
		return runtimejava.Descriptor{}, "", fmt.Errorf("Java runtime %q was not found; refresh the runtime inventory or select auto", runtimeID)
	}
	if minimum > 0 {
		for _, source := range []string{runtimejava.SourceManaged, runtimejava.SourceSystem} {
			for _, candidate := range inventory.Runtimes {
				if candidate.Source == source && candidate.Valid && candidate.Major == minimum {
					return candidate, "", nil
				}
			}
		}
		return runtimejava.Descriptor{}, "", fmt.Errorf("no compatible local Java runtime with exact Java %d is available; install or discover Java %d, or explicitly select a tested newer runtime", minimum, minimum)
	}
	for _, source := range []string{runtimejava.SourceManaged, runtimejava.SourceSystem} {
		for _, candidate := range inventory.Runtimes {
			if candidate.Source == source && candidate.Valid {
				return candidate, "", nil
			}
		}
	}
	return runtimejava.Descriptor{}, "", errors.New("no valid local Java runtime is available; install Java or configure a system runtime")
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
