//go:build !windows

package lifecycle

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/server"
)

type ScriptCandidate struct {
	Path     string `json:"path"`
	Platform string `json:"platform"`
}

func resolveHookCommand(stagedPath string, authoredArgs []string) (string, []string, error) {
	interpreter, err := resolveScriptInterpreter(stagedPath)
	if err != nil {
		return "", nil, fmt.Errorf("resolve staged Hook interpreter: %w", err)
	}
	return interpreter, append([]string{stagedPath}, authoredArgs...), nil
}

func resolveScriptDefinition(root string, process rootletinstance.Process, goos string) (resolvedInstanceLaunch, error) {
	if process.Script == nil {
		return resolvedInstanceLaunch{}, errors.New("process.script is required")
	}
	if goos == "windows" {
		return resolvedInstanceLaunch{}, &UnsupportedCapabilityError{Capability: "Windows script execution", Detail: "not available in Rootlet v1"}
	}
	target := valueOfString(process.Script.Unix)
	if target == "" {
		return resolvedInstanceLaunch{}, &UnsupportedCapabilityError{Capability: "Unix script execution", Detail: "process.script.unix is not declared for this host"}
	}
	portable := filepath.FromSlash(target)
	if err := validateRootFile(root, portable); err != nil {
		return resolvedInstanceLaunch{}, fmt.Errorf("validate process.script.unix: %w", err)
	}
	path := filepath.Join(root, portable)
	interpreter, err := resolveScriptInterpreter(path)
	if err != nil {
		return resolvedInstanceLaunch{}, err
	}
	args := append([]string{path}, process.Script.Args...)
	return resolvedInstanceLaunch{
		Spec:   LaunchSpec{Command: interpreter, Args: args, Dir: root},
		Target: target,
	}, nil
}

func resolveScriptInterpreter(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read script %q: %w", path, err)
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	line, _, _ := bytes.Cut(data, []byte{'\n'})
	line = bytes.TrimSuffix(line, []byte{'\r'})
	shebang := string(line)
	switch shebang {
	case "#!/bin/sh":
		return requireInterpreter("/bin/sh")
	case "#!/bin/bash":
		return requireInterpreter("/bin/bash")
	case "#!/usr/bin/env sh":
		return lookupInterpreter("sh")
	case "#!/usr/bin/env bash":
		return lookupInterpreter("bash")
	default:
		return "", fmt.Errorf("script %q has an unsupported shebang %q", path, shebang)
	}
}

func requireInterpreter(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("script interpreter %q is unavailable", path)
	}
	return path, nil
}

func lookupInterpreter(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("script interpreter %q is unavailable", name)
	}
	return path, nil
}

func discoverScriptCandidates(root string) ([]ScriptCandidate, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("scan script candidates: %w", err)
	}
	byName := make(map[string]os.DirEntry, len(entries))
	for _, entry := range entries {
		byName[entry.Name()] = entry
	}
	result := make([]ScriptCandidate, 0)
	seen := make(map[string]bool)
	for _, name := range []string{"run.sh", "start.sh", "server.sh"} {
		if entry, ok := byName[name]; ok && scriptCandidateValid(root, entry) {
			result = append(result, ScriptCandidate{Path: name, Platform: "unix"})
			seen[name] = true
		}
	}
	remaining := make([]string, 0)
	for _, entry := range entries {
		name := entry.Name()
		if seen[name] || !strings.HasSuffix(strings.ToLower(name), ".sh") || !scriptCandidateValid(root, entry) {
			continue
		}
		remaining = append(remaining, name)
	}
	sort.Strings(remaining)
	for _, name := range remaining {
		result = append(result, ScriptCandidate{Path: name, Platform: "unix"})
	}
	for _, name := range []string{"run.bat", "start.bat", "server.bat"} {
		if entry, ok := byName[name]; ok && !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			result = append(result, ScriptCandidate{Path: name, Platform: "windows"})
		}
	}
	return result, nil
}

func scriptCandidateValid(root string, entry os.DirEntry) bool {
	if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
		return false
	}
	info, err := entry.Info()
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		return false
	}
	_, err = resolveScriptInterpreter(filepath.Join(root, entry.Name()))
	return err == nil
}
