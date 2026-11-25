//go:build windows

package minecraft

import (
	"os"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

type ScriptCandidate struct {
	Path     string `json:"path"`
	Platform string `json:"platform"`
}

func resolveScriptDefinition(string, rootletinstance.Process, string) (resolvedInstanceLaunch, error) {
	return resolvedInstanceLaunch{}, &UnsupportedCapabilityError{Capability: "Windows script execution", Detail: "not available in Rootlet v1"}
}

func discoverScriptCandidates(root string) ([]ScriptCandidate, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool)
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			names[strings.ToLower(entry.Name())] = true
		}
	}
	result := make([]ScriptCandidate, 0)
	for _, name := range []string{"run.bat", "start.bat", "server.bat"} {
		if names[name] {
			result = append(result, ScriptCandidate{Path: name, Platform: "windows"})
		}
	}
	return result, nil
}
