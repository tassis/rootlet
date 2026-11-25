package minecraft

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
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
