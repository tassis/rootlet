//go:build windows

package lifecycle

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

func TestWindowsHookPreparationPlanBlocksMissingHostTarget(t *testing.T) {
	unix := "setup.sh"
	document := instanceconfig.Document{Definition: rootletinstance.Definition{Setup: rootletinstance.Setup{
		Mode: rootletinstance.SetupHook,
		Hook: &rootletinstance.HookSetup{Unix: &unix, Args: []string{}, TimeoutSeconds: 30},
	}}}
	var step PreparationPlanStep
	for _, candidate := range (&Manager{}).buildPreparationPlan(context.Background(), document) {
		if candidate.ID == "hook-support" {
			step = candidate
			break
		}
	}
	if step.Decision != "blocked" || !strings.Contains(step.Detail, "Windows") {
		t.Fatalf("missing host Hook plan = %#v", step)
	}
}

func TestWindowsHookControlledAdapterPreservesSafeArgumentsAndCwd(t *testing.T) {
	root := t.TempDir()
	content := []byte("@echo off\r\n> hook-result.txt (\r\n  echo [%~1]\r\n  echo [%~2]\r\n  echo [%~3]\r\n  echo [%CD%]\r\n)\r\n")
	if err := os.WriteFile(filepath.Join(root, "setup.bat"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(content))
	staged, err := stageVerifiedSetupInput(context.Background(), root, "setup.bat", digest)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Close()
	command, args, err := resolveHookCommand(staged.Path, []string{"", "two words", `path\value`})
	if err != nil {
		t.Fatal(err)
	}
	if err := runPreparationCommand(context.Background(), command, args, root, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "hook-result.txt"))
	if err != nil {
		t.Fatal(err)
	}
	result := strings.ReplaceAll(string(data), "\r\n", "\n")
	if result != "[]\n[two words]\n[path\\value]\n["+root+"]\n" {
		t.Fatalf("Hook result = %q", result)
	}
}
