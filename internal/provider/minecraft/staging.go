package minecraft

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
	"github.com/tassis/rootlet/internal/server"
)

func (p *Provider) Stage(ctx context.Context, request provider.StageRequest) (provider.StageResult, error) {
	result := provider.StageResult{Spec: request.Spec}
	definition, local := request.Definition, request.Local
	if definition.Setup.Mode != server.SetupManaged {
		return result, nil
	}
	config, err := ReadConfig(definition)
	if err != nil {
		return result, err
	}
	if config.Platform == "vanilla" && local.Setup.Managed != nil && local.Setup.Managed.InstallerInput.ProviderArtifact != nil {
		result.Integrity = &local.Setup.Managed.InstallerInput.ProviderArtifact.Integrity
	}
	if definition.Process.Family != server.FamilyJava || config.Platform != "fabric" {
		return result, nil
	}
	snapshot := managed.FabricSnapshot{Minecraft: config.Version}
	if config.PlatformVersion != nil {
		snapshot.Loader = *config.PlatformVersion
	}
	if local.Setup.Managed != nil && local.Setup.Managed.InstallerInput.ProviderArtifact != nil {
		locked, err := managed.DecodeFabricArtifactID(local.Setup.Managed.InstallerInput.ProviderArtifact.ID)
		if err != nil {
			return provider.StageResult{}, fmt.Errorf("read locked Fabric launch requirements: %w", err)
		}
		snapshot = locked
	}
	closure, err := managed.InspectFabricLaunch(request.Root, snapshot)
	if err != nil {
		return provider.StageResult{}, fmt.Errorf("validate Fabric launch closure: %w", err)
	}
	staged, err := stageFabricLaunchClosure(ctx, request.Root, closure, snapshot)
	if err != nil {
		return provider.StageResult{}, fmt.Errorf("stage Fabric launch closure: %w", err)
	}
	original := filepath.Join(request.Root, filepath.FromSlash(request.Target))
	result.Spec.Args = append([]string{}, result.Spec.Args...)
	replaced, jarIndex := false, -1
	for index, argument := range result.Spec.Args {
		if argument == original {
			result.Spec.Args[index], replaced = staged.Path, true
			if index > 0 && result.Spec.Args[index-1] == "-jar" {
				jarIndex = index - 1
			}
		}
	}
	if !replaced || jarIndex < 0 {
		_ = staged.Close()
		return provider.StageResult{}, errors.New("resolved Fabric launcher is missing from launch arguments")
	}
	property := "-Dfabric.gameJarPath=" + filepath.Join(filepath.Dir(staged.Path), filepath.FromSlash(closure.Server))
	result.Spec.Args = append(result.Spec.Args[:jarIndex], append([]string{property}, result.Spec.Args[jarIndex:]...)...)
	result.Handled, result.Inputs = true, []stagedSetupInput{staged}
	return result, nil
}
