package minecraft

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	runtimejava "github.com/tassis/rootlet/internal/java"
	"github.com/tassis/rootlet/internal/manifest"
)

const DriverID = "minecraft-java"

type LaunchSpec struct {
	Command string
	Args    []string
	Dir     string
}

type LaunchConfig struct {
	Type            string   `json:"type" toml:"type"`
	Java            string   `json:"java,omitempty" toml:"java,omitempty"`
	JavaRuntime     string   `json:"javaRuntime,omitempty" toml:"java_runtime,omitempty"`
	JavaVersion     int      `json:"javaVersion,omitempty" toml:"java_version,omitzero"`
	InitialMemory   string   `json:"initialMemory" toml:"initial_memory"`
	MaximumMemory   string   `json:"maximumMemory" toml:"maximum_memory"`
	JVMArgs         []string `json:"jvmArgs" toml:"jvm_args,omitempty"`
	Jar             string   `json:"jar,omitempty" toml:"jar,omitempty"`
	UnixArgsFile    string   `json:"unixArgsFile,omitempty" toml:"unix_args_file,omitempty"`
	WindowsArgsFile string   `json:"windowsArgsFile,omitempty" toml:"windows_args_file,omitempty"`
	ServerArgs      []string `json:"serverArgs" toml:"server_args,omitempty"`
}

type resolvedLaunch struct {
	Config LaunchConfig
	Spec   LaunchSpec
	Target string
	Java   runtimejava.Descriptor
}

type JavaRuntimeInventory interface {
	LocalInventory(context.Context) (runtimejava.Inventory, error)
}

func resolveMinecraftLaunch(root string, document manifest.Document) (resolvedLaunch, error) {
	return resolveMinecraftLaunchForOS(root, document, runtime.GOOS)
}

func resolveMinecraftLaunchForOS(root string, document manifest.Document, goos string) (resolvedLaunch, error) {
	config, err := decodeMinecraftLaunch(document)
	if err != nil {
		return resolvedLaunch{}, err
	}
	provider, err := newLocalJavaRuntimeInventory(root)
	if err != nil {
		return resolvedLaunch{}, err
	}
	return resolveMinecraftConfigWithInventoryForOS(context.Background(), root, config, goos, provider)
}

func resolveMinecraftConfigForOS(root string, config LaunchConfig, goos string) (resolvedLaunch, error) {
	provider, err := newLocalJavaRuntimeInventory(root)
	if err != nil {
		return resolvedLaunch{}, err
	}
	return resolveMinecraftConfigWithInventoryForOS(context.Background(), root, config, goos, provider)
}

func resolveMinecraftConfigWithInventoryForOS(ctx context.Context, root string, config LaunchConfig, goos string, provider JavaRuntimeInventory) (resolvedLaunch, error) {
	selected, err := resolveJavaRuntime(ctx, config, provider)
	if err != nil {
		return resolvedLaunch{}, err
	}

	args := []string{"-Xms" + config.InitialMemory, "-Xmx" + config.MaximumMemory}
	args = append(args, config.JVMArgs...)
	var target string
	switch config.Type {
	case "jar":
		if config.Jar == "" {
			return resolvedLaunch{}, errors.New("launch.jar is required for launch type jar")
		}
		if err := validateRootFile(root, config.Jar); err != nil {
			return resolvedLaunch{}, fmt.Errorf("validate launch.jar: %w", err)
		}
		target = filepath.Clean(config.Jar)
		args = append(args, "-jar", target)
	case "argfile":
		if goos == "windows" {
			target = config.WindowsArgsFile
		} else {
			target = config.UnixArgsFile
		}
		if target == "" {
			return resolvedLaunch{}, fmt.Errorf("launch.%s_args_file is required on %s", platformName(goos), goos)
		}
		if err := validateRootFile(root, target); err != nil {
			return resolvedLaunch{}, fmt.Errorf("validate launch argument file: %w", err)
		}
		target = filepath.Clean(target)
		args = append(args, "@"+target)
	default:
		return resolvedLaunch{}, fmt.Errorf("unsupported Minecraft launch type %q", config.Type)
	}
	args = append(args, config.ServerArgs...)

	return resolvedLaunch{
		Config: config,
		Target: target,
		Java:   selected,
		Spec: LaunchSpec{
			Command: selected.Executable,
			Args:    args,
			Dir:     root,
		},
	}, nil
}

func decodeMinecraftLaunch(document manifest.Document) (LaunchConfig, error) {
	if document.Service.Type != DriverID {
		return LaunchConfig{}, fmt.Errorf("unsupported service.type %q", document.Service.Type)
	}
	var config LaunchConfig
	if err := document.DecodeLaunch(&config); err != nil {
		return LaunchConfig{}, err
	}
	return normalizeMinecraftLaunch(config)
}

func normalizeMinecraftLaunch(config LaunchConfig) (LaunchConfig, error) {
	config.Type = strings.TrimSpace(config.Type)
	config.Java = strings.TrimSpace(config.Java)
	config.JavaRuntime = strings.TrimSpace(config.JavaRuntime)
	if config.Java != "" && config.JavaRuntime != "" {
		return LaunchConfig{}, errors.New("java and java_runtime cannot both be set")
	}
	if config.Java == "" && config.JavaRuntime == "" {
		config.JavaRuntime = "auto"
	}
	config.InitialMemory = firstNonEmpty(strings.TrimSpace(config.InitialMemory), "1G")
	config.MaximumMemory = firstNonEmpty(strings.TrimSpace(config.MaximumMemory), "2G")
	config.Jar = strings.TrimSpace(config.Jar)
	config.UnixArgsFile = strings.TrimSpace(config.UnixArgsFile)
	config.WindowsArgsFile = strings.TrimSpace(config.WindowsArgsFile)
	if config.JavaVersion < 0 {
		return LaunchConfig{}, errors.New("java_version cannot be negative")
	}
	if err := validateMemoryRange(config.InitialMemory, config.MaximumMemory); err != nil {
		return LaunchConfig{}, err
	}
	switch config.Type {
	case "jar":
		if config.Jar == "" {
			return LaunchConfig{}, errors.New("launch.jar is required for launch type jar")
		}
		if err := validateRelativeLaunchPath(config.Jar); err != nil {
			return LaunchConfig{}, fmt.Errorf("validate launch.jar: %w", err)
		}
	case "argfile":
		if config.UnixArgsFile == "" && config.WindowsArgsFile == "" {
			return LaunchConfig{}, errors.New("launch.unix_args_file or launch.windows_args_file is required for launch type argfile")
		}
		for name, value := range map[string]string{"unix_args_file": config.UnixArgsFile, "windows_args_file": config.WindowsArgsFile} {
			if value != "" {
				if err := validateRelativeLaunchPath(value); err != nil {
					return LaunchConfig{}, fmt.Errorf("validate launch.%s: %w", name, err)
				}
			}
		}
	default:
		return LaunchConfig{}, fmt.Errorf("unsupported Minecraft launch type %q", config.Type)
	}
	return config, nil
}

func resolveJavaRuntime(ctx context.Context, config LaunchConfig, provider JavaRuntimeInventory) (runtimejava.Descriptor, error) {
	if config.JavaRuntime == "" {
		if !javaAvailable(config.Java) {
			return runtimejava.Descriptor{}, fmt.Errorf("legacy Java executable is unavailable: %s", config.Java)
		}
		selected := runtimejava.Descriptor{DisplayName: "Legacy Java executable", Source: "legacy", Executable: config.Java, Valid: true}
		if config.JavaVersion == 0 {
			return selected, nil
		}
		probe, err := runtimejava.Probe(ctx, config.Java)
		if err != nil {
			return runtimejava.Descriptor{}, fmt.Errorf("check legacy Java executable %q: %w", config.Java, err)
		}
		selected.Vendor = probe.Vendor
		selected.Version = probe.Version
		selected.Major = probe.Major
		selected.Architecture = probe.Architecture
		if selected.Major < config.JavaVersion {
			return runtimejava.Descriptor{}, fmt.Errorf("Java %d or newer is required; legacy executable provides Java %d", config.JavaVersion, selected.Major)
		}
		return selected, nil
	}
	if provider == nil {
		return runtimejava.Descriptor{}, errors.New("Java runtime inventory is not configured")
	}
	inventory, err := provider.LocalInventory(ctx)
	if err != nil {
		return runtimejava.Descriptor{}, fmt.Errorf("discover local Java runtimes: %w", err)
	}
	if config.JavaRuntime != "auto" {
		for _, candidate := range inventory.Runtimes {
			if candidate.ID != config.JavaRuntime {
				continue
			}
			if !candidate.Valid {
				detail := firstNonEmpty(candidate.Error, "the runtime failed validation")
				return runtimejava.Descriptor{}, fmt.Errorf("Java runtime %q is not ready: %s", candidate.ID, detail)
			}
			if candidate.Major < config.JavaVersion {
				return runtimejava.Descriptor{}, fmt.Errorf("Java runtime %q provides Java %d, but Java %d or newer is required", candidate.ID, candidate.Major, config.JavaVersion)
			}
			return candidate, nil
		}
		return runtimejava.Descriptor{}, fmt.Errorf("Java runtime %q was not found; refresh the runtime inventory or select auto", config.JavaRuntime)
	}

	for _, source := range []string{runtimejava.SourceManaged, runtimejava.SourceSystem} {
		for _, candidate := range inventory.Runtimes {
			if candidate.Source == source && candidate.Valid && candidate.Major >= config.JavaVersion {
				return candidate, nil
			}
		}
	}
	if config.JavaVersion > 0 {
		return runtimejava.Descriptor{}, fmt.Errorf("no compatible local Java runtime is available; install or discover Java %d or newer", config.JavaVersion)
	}
	return runtimejava.Descriptor{}, errors.New("no valid local Java runtime is available; install Java or configure a system runtime")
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

func validateMemoryRange(initial, maximum string) error {
	initialBytes, err := parseMemory(initial)
	if err != nil {
		return fmt.Errorf("invalid initial_memory: %w", err)
	}
	maximumBytes, err := parseMemory(maximum)
	if err != nil {
		return fmt.Errorf("invalid maximum_memory: %w", err)
	}
	if initialBytes > maximumBytes {
		return errors.New("initial_memory cannot exceed maximum_memory")
	}
	return nil
}

func parseMemory(value string) (uint64, error) {
	if value == "" {
		return 0, errors.New("value is required")
	}
	number := value
	multiplier := uint64(1)
	last := rune(value[len(value)-1])
	if unicode.IsLetter(last) {
		number = value[:len(value)-1]
		switch unicode.ToUpper(last) {
		case 'K':
			multiplier = 1024
		case 'M':
			multiplier = 1024 * 1024
		case 'G':
			multiplier = 1024 * 1024 * 1024
		case 'T':
			multiplier = 1024 * 1024 * 1024 * 1024
		default:
			return 0, fmt.Errorf("unsupported unit %q", string(last))
		}
	}
	amount, err := strconv.ParseUint(number, 10, 64)
	if err != nil || amount == 0 {
		return 0, fmt.Errorf("expected a positive integer with optional K, M, G, or T suffix")
	}
	if amount > ^uint64(0)/multiplier {
		return 0, errors.New("value is too large")
	}
	return amount * multiplier, nil
}

func platformName(goos string) string {
	if goos == "windows" {
		return "windows"
	}
	return "unix"
}
