package managed

import (
	"context"
	"fmt"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

type ResolveRequest struct {
	Expected         instanceconfig.State
	Locked           *Artifact
	MinecraftVersion string
	PlatformVersion  string
	InstallerInput   rootletinstance.InstallerInput
	JavaMinimum      *int
	Completed        bool
}

type Resolution struct {
	Acquisition Acquisition
	State       instanceconfig.State
	JavaMajor   *int
	Launch      *rootletinstance.GeneratedLaunch
	Installer   *ResolvedInstaller
	Minecraft   string
	Platform    string
}

type ResolvedInstaller struct {
	Source    string
	Path      string
	Integrity Integrity
}

type CommandRunner func(context.Context, string, []string, string) error

type PrepareRequest struct {
	Root           string
	JavaExecutable string
	InstallerPath  string
	Run            CommandRunner
	Timeout        time.Duration
}

type Adapter interface {
	Resolve(context.Context, *Acquirer, ResolveRequest) (Resolution, error)
	Prepare(context.Context, Resolution, PrepareRequest) (rootletinstance.GeneratedLaunch, error)
	LockedJavaMajor(Artifact, ResolveRequest) (*int, error)
}

func AdapterFor(platform string) (Adapter, bool) {
	switch platform {
	case "vanilla":
		return VanillaAdapter{}, true
	case "fabric":
		return FabricAdapter{}, true
	case "neoforge":
		return NeoForgeAdapter{}, true
	case "forge":
		return ForgeAdapter{}, true
	default:
		return nil, false
	}
}

type VanillaAdapter struct{}

func (VanillaAdapter) Resolve(ctx context.Context, acquirer *Acquirer, request ResolveRequest) (Resolution, error) {
	prepared, err := PrepareVanilla(ctx, acquirer, request.Expected, request.Locked, request.MinecraftVersion)
	if err != nil {
		return Resolution{}, err
	}
	launch := prepared.Launch
	return Resolution{
		Acquisition: prepared.Acquisition,
		State:       prepared.Acquisition.State,
		JavaMajor:   prepared.JavaMajor,
		Launch:      &launch,
		Minecraft:   request.MinecraftVersion,
		Platform:    "vanilla",
	}, nil
}

func (VanillaAdapter) Prepare(_ context.Context, resolution Resolution, _ PrepareRequest) (rootletinstance.GeneratedLaunch, error) {
	if resolution.Launch == nil {
		return rootletinstance.GeneratedLaunch{}, fmt.Errorf("Vanilla resolution did not produce a launch target")
	}
	return *resolution.Launch, nil
}

func (VanillaAdapter) LockedJavaMajor(artifact Artifact, request ResolveRequest) (*int, error) {
	_, major, err := VanillaLockedRequirements(artifact, request.MinecraftVersion)
	return major, err
}
