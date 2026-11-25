package minecraft

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
)

func stageFinalLaunch(ctx context.Context, root string, state instanceState) (resolvedInstanceLaunch, []stagedSetupInput, error) {
	resolved := resolvedInstanceLaunch{Spec: state.spec, Target: state.target}
	process := state.document.Definition.Process
	var relative string
	switch process.Family {
	case rootletinstance.FamilyExec:
		if process.Exec == nil || !strings.Contains(process.Exec.Command, "/") {
			return resolved, nil, nil
		}
		relative = process.Exec.Command
	case rootletinstance.FamilyScript:
		if process.Script == nil {
			return resolved, nil, nil
		}
		if runtime.GOOS == "windows" {
			relative = valueOfString(process.Script.Windows)
		} else {
			relative = valueOfString(process.Script.Unix)
		}
	case rootletinstance.FamilyJava:
		relative = state.target
	}
	if relative == "" {
		return resolved, nil, nil
	}
	if process.Family == rootletinstance.FamilyJava && state.document.Definition.Setup.Mode == rootletinstance.SetupManaged && state.document.Definition.Minecraft != nil && state.document.Definition.Minecraft.Platform == "fabric" {
		snapshot := managedprovider.FabricSnapshot{
			Minecraft: state.document.Definition.Minecraft.Version,
			Loader:    valueOfString(state.document.Definition.Minecraft.PlatformVersion),
		}
		managed := state.document.Local.Setup.Managed
		if managed != nil && managed.InstallerInput.ProviderArtifact != nil {
			locked, err := managedprovider.DecodeFabricArtifactID(managed.InstallerInput.ProviderArtifact.ID)
			if err != nil {
				return resolvedInstanceLaunch{}, nil, fmt.Errorf("read locked Fabric launch requirements: %w", err)
			}
			snapshot = locked
		}
		closure, err := managedprovider.InspectFabricLaunch(root, snapshot)
		if err != nil {
			return resolvedInstanceLaunch{}, nil, fmt.Errorf("validate Fabric launch closure: %w", err)
		}
		staged, err := stageFabricLaunchClosure(ctx, root, closure, snapshot)
		if err != nil {
			return resolvedInstanceLaunch{}, nil, fmt.Errorf("stage Fabric launch closure: %w", err)
		}
		original := filepath.Join(root, filepath.FromSlash(relative))
		resolved.Spec.Args = append([]string{}, resolved.Spec.Args...)
		replaced := false
		jarIndex := -1
		for index, argument := range resolved.Spec.Args {
			if argument == original {
				resolved.Spec.Args[index] = staged.Path
				replaced = true
				if index > 0 && resolved.Spec.Args[index-1] == "-jar" {
					jarIndex = index - 1
				}
			}
		}
		if !replaced || jarIndex < 0 {
			_ = staged.Close()
			return resolvedInstanceLaunch{}, nil, errors.New("resolved Fabric launcher is missing from launch arguments")
		}
		serverProperty := "-Dfabric.gameJarPath=" + filepath.Join(filepath.Dir(staged.Path), filepath.FromSlash(closure.Server))
		resolved.Spec.Args = append(resolved.Spec.Args[:jarIndex], append([]string{serverProperty}, resolved.Spec.Args[jarIndex:]...)...)
		return resolved, []stagedSetupInput{staged}, nil
	}
	var expectedIntegrity *rootletinstance.Integrity
	if definition := state.document.Definition; definition.Setup.Mode == rootletinstance.SetupManaged && definition.Minecraft != nil && definition.Minecraft.Platform == "vanilla" && state.document.Local.Setup.Managed != nil && state.document.Local.Setup.Managed.InstallerInput.ProviderArtifact != nil {
		expectedIntegrity = &state.document.Local.Setup.Managed.InstallerInput.ProviderArtifact.Integrity
	}
	staged, err := stageFinalTarget(ctx, root, relative, expectedIntegrity)
	if err != nil {
		return resolvedInstanceLaunch{}, nil, fmt.Errorf("stage final launch target %q: %w", relative, err)
	}
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			_ = staged.Close()
		}
	}()
	switch process.Family {
	case rootletinstance.FamilyExec:
		resolved.Spec.Command = staged.Path
	case rootletinstance.FamilyScript:
		interpreter, err := resolveStagedProcessScript(staged.Path)
		if err != nil {
			return resolvedInstanceLaunch{}, nil, fmt.Errorf("resolve staged process script: %w", err)
		}
		resolved.Spec.Command = interpreter
		if len(resolved.Spec.Args) == 0 {
			return resolvedInstanceLaunch{}, nil, errors.New("resolved script arguments are incomplete")
		}
		resolved.Spec.Args = append([]string{}, resolved.Spec.Args...)
		resolved.Spec.Args[0] = staged.Path
	case rootletinstance.FamilyJava:
		original := filepath.Join(root, filepath.FromSlash(relative))
		resolved.Spec.Args = append([]string{}, resolved.Spec.Args...)
		replaced := false
		for index, argument := range resolved.Spec.Args {
			switch argument {
			case original:
				resolved.Spec.Args[index] = staged.Path
				replaced = true
			case "@" + original:
				resolved.Spec.Args[index] = "@" + staged.Path
				replaced = true
			}
		}
		if !replaced {
			return resolvedInstanceLaunch{}, nil, errors.New("resolved Java target is missing from launch arguments")
		}
	}
	cleanupOnError = false
	return resolved, []stagedSetupInput{staged}, nil
}

func closeStagedInputs(inputs []stagedSetupInput) {
	for _, input := range inputs {
		_ = input.Close()
	}
}
