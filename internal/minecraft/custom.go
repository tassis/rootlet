package minecraft

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tassis/rootlet/internal/manifest"
)

const CustomDriverID = "custom"

type CustomLaunchConfig struct {
	Command          string   `json:"command" toml:"command"`
	Args             []string `json:"args" toml:"args,omitempty"`
	WorkingDirectory string   `json:"workingDirectory" toml:"working_directory,omitempty"`
	StopCommand      string   `json:"stopCommand" toml:"stop_command"`
}

type resolvedCustomLaunch struct {
	Config CustomLaunchConfig
	Spec   LaunchSpec
	Target string
}

func decodeCustomLaunch(document manifest.Document) (CustomLaunchConfig, error) {
	if document.Service.Type != CustomDriverID {
		return CustomLaunchConfig{}, fmt.Errorf("unsupported service.type %q", document.Service.Type)
	}
	var config CustomLaunchConfig
	if err := document.DecodeLaunch(&config); err != nil {
		return CustomLaunchConfig{}, err
	}
	return normalizeCustomLaunch(config)
}

func normalizeCustomLaunch(config CustomLaunchConfig) (CustomLaunchConfig, error) {
	config.Command = strings.TrimSpace(config.Command)
	config.WorkingDirectory = strings.TrimSpace(config.WorkingDirectory)
	config.StopCommand = strings.TrimSpace(config.StopCommand)
	if config.Command == "" {
		return CustomLaunchConfig{}, errors.New("launch.command is required for custom instances")
	}
	if config.WorkingDirectory == "" {
		config.WorkingDirectory = "."
	}
	if filepath.IsAbs(config.WorkingDirectory) || config.WorkingDirectory == ".." || strings.HasPrefix(filepath.Clean(config.WorkingDirectory), ".."+string(filepath.Separator)) {
		return CustomLaunchConfig{}, errors.New("launch.working_directory must stay inside the managed root")
	}
	if config.StopCommand == "" {
		return CustomLaunchConfig{}, errors.New("launch.stop_command is required for custom instances")
	}
	if strings.ContainsAny(config.StopCommand, "\r\n") {
		return CustomLaunchConfig{}, errors.New("launch.stop_command must be a single line")
	}
	for _, arg := range config.Args {
		if strings.ContainsRune(arg, 0) {
			return CustomLaunchConfig{}, errors.New("launch.args cannot contain NUL bytes")
		}
	}
	return config, nil
}

func resolveCustomLaunch(root string, config CustomLaunchConfig) (resolvedCustomLaunch, error) {
	directory, err := resolveRootDirectory(root, config.WorkingDirectory)
	if err != nil {
		return resolvedCustomLaunch{}, fmt.Errorf("validate launch.working_directory: %w", err)
	}
	command := config.Command
	switch {
	case filepath.IsAbs(command):
		if !javaAvailable(command) {
			return resolvedCustomLaunch{}, fmt.Errorf("custom executable is unavailable: %s", command)
		}
	case strings.ContainsAny(command, `/\`):
		if err := validateRootFile(root, command); err != nil {
			return resolvedCustomLaunch{}, fmt.Errorf("validate launch.command: %w", err)
		}
		command = filepath.Join(root, filepath.Clean(command))
		if !javaAvailable(command) {
			return resolvedCustomLaunch{}, fmt.Errorf("custom executable is unavailable: %s", config.Command)
		}
	default:
		resolved, err := exec.LookPath(command)
		if err != nil {
			return resolvedCustomLaunch{}, fmt.Errorf("custom executable is unavailable: %s", command)
		}
		command = resolved
	}
	return resolvedCustomLaunch{
		Config: config,
		Spec: LaunchSpec{
			Command: command,
			Args:    append([]string{}, config.Args...),
			Dir:     directory,
		},
		Target: config.Command,
	}, nil
}

func resolveRootDirectory(root, relative string) (string, error) {
	path := filepath.Join(root, filepath.Clean(relative))
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("directory %q is unavailable: %w", relative, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("path %q is not a directory", relative)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve managed root: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve directory %q: %w", relative, err)
	}
	contained, err := filepath.Rel(realRoot, realPath)
	if err != nil || contained == ".." || strings.HasPrefix(contained, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("directory %q resolves outside the managed root", relative)
	}
	return path, nil
}
