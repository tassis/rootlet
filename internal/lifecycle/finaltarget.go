package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	ownedprocess "github.com/tassis/rootlet/internal/process"
	gameprovider "github.com/tassis/rootlet/internal/provider"
	rootletinstance "github.com/tassis/rootlet/internal/server"
)

func StageLaunch(ctx context.Context, request gameprovider.StageRequest, game gameprovider.LaunchProvider) (ResolvedLaunch, []ownedprocess.StagedInput, error) {
	root := request.Root
	resolved := resolvedInstanceLaunch{Spec: request.Spec, Target: request.Target}
	process := request.Definition.Process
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
		relative = request.Target
	}
	if relative == "" {
		return resolved, nil, nil
	}
	var expectedIntegrity *rootletinstance.Integrity
	if game != nil {
		staged, err := game.Stage(ctx, request)
		if err != nil {
			return resolvedInstanceLaunch{}, nil, err
		}
		if staged.Handled {
			resolved.Spec = staged.Spec
			return resolved, staged.Inputs, nil
		}
		expectedIntegrity = staged.Integrity
	}
	staged, err := ownedprocess.StageFinalTarget(ctx, root, relative, expectedIntegrity)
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
		interpreter, err := resolveScriptInterpreter(staged.Path)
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
	return resolved, []ownedprocess.StagedInput{staged}, nil
}

func closeStagedInputs(inputs []ownedprocess.StagedInput) {
	for _, input := range inputs {
		_ = input.Close()
	}
}
