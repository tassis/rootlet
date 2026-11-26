package java

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tassis/rootlet/internal/server"
)

type SelectionRequest struct {
	RuntimeID      string
	MinimumVersion *int
}

type Selection struct {
	Runtime Descriptor
	Warning string
}

func EffectiveMajor(declared, required *int) *int {
	if declared == nil && required == nil {
		return nil
	}
	major := 0
	if declared != nil {
		major = *declared
	}
	if required != nil && *required > major {
		major = *required
	}
	return &major
}

func HasExact(inventory Inventory, major int) bool {
	for _, candidate := range inventory.Runtimes {
		if candidate.Valid && candidate.Major == major && (candidate.Source == SourceManaged || candidate.Source == SourceSystem) {
			return true
		}
	}
	return false
}

// SelectRuntime only inspects local runtimes; it never installs or loads a catalog.
func SelectRuntime(ctx context.Context, request SelectionRequest, provider InventoryProvider) (Selection, error) {
	if provider == nil {
		return Selection{}, errors.New("Java runtime inventory is not configured")
	}
	inventory, err := provider.LocalInventory(ctx)
	if err != nil {
		return Selection{}, fmt.Errorf("discover local Java runtimes: %w", err)
	}
	minimum := 0
	if request.MinimumVersion != nil {
		minimum = *request.MinimumVersion
	}
	runtimeID := strings.TrimSpace(request.RuntimeID)
	if runtimeID == "" {
		return Selection{}, errors.New("local.java.runtime is required")
	}
	if runtimeID != "auto" {
		for _, candidate := range inventory.Runtimes {
			if candidate.ID != runtimeID {
				continue
			}
			if !candidate.Valid {
				detail := candidate.Error
				if detail == "" {
					detail = "the runtime failed validation"
				}
				return Selection{}, fmt.Errorf("Java runtime %q is not ready: %s", candidate.ID, detail)
			}
			selection := Selection{Runtime: candidate}
			if minimum > 0 && candidate.Major < minimum {
				selection.Warning = fmt.Sprintf("Java runtime %q provides Java %d below the recommended minimum Java %d", candidate.ID, candidate.Major, minimum)
			} else if minimum > 0 && candidate.Major > minimum {
				selection.Warning = fmt.Sprintf("Java runtime %q provides Java %d instead of the declared Java %d; verify server compatibility", candidate.ID, candidate.Major, minimum)
			}
			return selection, nil
		}
		return Selection{}, fmt.Errorf("Java runtime %q was not found; refresh the runtime inventory or select auto", runtimeID)
	}
	if minimum > 0 {
		for _, source := range []string{SourceManaged, SourceSystem} {
			for _, candidate := range inventory.Runtimes {
				if candidate.Source == source && candidate.Valid && candidate.Major == minimum {
					return Selection{Runtime: candidate}, nil
				}
			}
		}
		return Selection{}, fmt.Errorf("no compatible local Java runtime with exact Java %d is available; install or discover Java %d, or explicitly select a tested newer runtime", minimum, minimum)
	}
	for _, source := range []string{SourceManaged, SourceSystem} {
		for _, candidate := range inventory.Runtimes {
			if candidate.Source == source && candidate.Valid {
				return Selection{Runtime: candidate}, nil
			}
		}
	}
	return Selection{}, errors.New("no valid local Java runtime is available; install Java or configure a system runtime")
}

// LaunchRequest carries Java options together, without repeating their fields
// across provider and runtime DTOs. Target must already be validated for this root.
type LaunchRequest struct {
	Process    server.JavaProcess
	Executable string
	Root       string
	Target     string
}

// BuildLaunch assembles argv without a shell or filesystem/network side effects.
// The caller owns target validation and final verified staging before execution.
func BuildLaunch(request LaunchRequest) (server.LaunchSpec, error) {
	process := request.Process
	args := append([]string{}, process.JVMArgs...)
	if process.InitialHeap != nil {
		args = append(args, "-Xms"+*process.InitialHeap)
	}
	if process.MaximumHeap != nil {
		args = append(args, "-Xmx"+*process.MaximumHeap)
	}
	target := filepath.Join(request.Root, filepath.FromSlash(request.Target))
	switch process.Mode {
	case "jar":
		args = append(args, "-jar", target)
	case "argfile":
		args = append(args, "@"+target)
	default:
		return server.LaunchSpec{}, fmt.Errorf("unsupported Java mode %q", process.Mode)
	}
	args = append(args, process.Args...)
	return server.LaunchSpec{Command: request.Executable, Args: args, Dir: request.Root}, nil
}
