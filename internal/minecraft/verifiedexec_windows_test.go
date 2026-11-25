//go:build windows

package minecraft

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWindowsPreparationJobContainsImmediateDescendantAndKillsOnCancel(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	script := `$child = Start-Process -PassThru powershell.exe -ArgumentList '-NoProfile','-NonInteractive','-Command','Start-Sleep -Seconds 300'; Set-Content -Path child-pid -Value $child.Id; Set-Content -Path parent-started -Value yes; Wait-Process -Id $child.Id`
	go func() {
		done <- runPreparationCommand(ctx, "powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", script}, root, nil)
	}()
	waitForWindowsFile(t, filepath.Join(root, "parent-started"))
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runPreparationCommand() error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled preparation did not return")
	}
	data, err := os.ReadFile(filepath.Join(root, "child-pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("tasklist.exe", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(output), strconv.Itoa(pid)) {
		t.Fatalf("Job descendant %d remains: %s", pid, output)
	}
}

func waitForWindowsFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
