//go:build !windows

package minecraft

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

func TestUnixScriptResolutionAcceptsExactShebangFormsWithBOMAndCRLF(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		name    string
		content string
	}{
		{name: "bin-sh", content: "#!/bin/sh\necho ok\n"},
		{name: "bin-bash-crlf", content: "#!/bin/bash\r\necho ok\r\n"},
		{name: "env-sh-bom", content: "\xef\xbb\xbf#!/usr/bin/env sh\necho ok\n"},
		{name: "env-bash", content: "#!/usr/bin/env bash\necho ok\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(root, test.name+".sh")
			mustWrite(t, path, test.content)
			process := rootletinstance.Process{
				Family: rootletinstance.FamilyScript,
				Script: &rootletinstance.ScriptProcess{Unix: stringPointerIfSet(test.name + ".sh"), Args: []string{"--safe"}},
				Stop:   rootletinstance.StopPolicy{Method: "kill"},
			}
			resolved, err := resolveScriptDefinition(root, process, "linux")
			if err != nil {
				t.Fatalf("resolveScriptDefinition() error = %v", err)
			}
			if !reflect.DeepEqual(resolved.Spec.Args, []string{path, "--safe"}) {
				t.Fatalf("args = %#v", resolved.Spec.Args)
			}
		})
	}
}

func TestUnixScriptResolutionRejectsEnvOptionsAndWindowsExecution(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "run.sh")
	mustWrite(t, path, "#!/usr/bin/env -S bash\necho no\n")
	process := rootletinstance.Process{
		Family: rootletinstance.FamilyScript,
		Script: &rootletinstance.ScriptProcess{Unix: stringPointerIfSet("run.sh"), Windows: stringPointerIfSet("run.bat"), Args: []string{}},
		Stop:   rootletinstance.StopPolicy{Method: "kill"},
	}
	if _, err := resolveScriptDefinition(root, process, "linux"); err == nil || !strings.Contains(err.Error(), "unsupported shebang") {
		t.Fatalf("Unix resolution error = %v", err)
	}
	if _, err := resolveScriptDefinition(root, process, "windows"); !errors.Is(err, ErrUnsupportedCapability) {
		t.Fatalf("Windows resolution error = %v", err)
	}
}

func TestDiscoverScriptCandidatesUsesStableRankingAndValidation(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"server.sh": "#!/bin/sh\n", "zeta.sh": "#!/bin/bash\n", "run.sh": "#!/usr/bin/env sh\n", "alpha.sh": "#!/bin/sh\n",
		"bad.sh": "#!/usr/bin/env -S bash\n", "run.bat": "@echo off\n", "start.bat": "@echo off\n",
	} {
		mustWrite(t, filepath.Join(root, name), content)
		if strings.HasSuffix(name, ".sh") && name != "bad.sh" {
			if err := os.Chmod(filepath.Join(root, name), 0o700); err != nil {
				t.Fatalf("chmod %s: %v", name, err)
			}
		}
	}
	mustWrite(t, filepath.Join(root, "not-executable.sh"), "#!/bin/sh\n")
	if err := os.Symlink(filepath.Join(root, "run.sh"), filepath.Join(root, "linked.sh")); err != nil {
		t.Fatalf("create script symlink: %v", err)
	}

	got, err := discoverScriptCandidates(root)
	if err != nil {
		t.Fatalf("discoverScriptCandidates() error = %v", err)
	}
	want := []ScriptCandidate{
		{Path: "run.sh", Platform: "unix"}, {Path: "server.sh", Platform: "unix"},
		{Path: "alpha.sh", Platform: "unix"}, {Path: "zeta.sh", Platform: "unix"},
		{Path: "run.bat", Platform: "windows"}, {Path: "start.bat", Platform: "windows"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %#v, want %#v", got, want)
	}
}

func TestKillStopPolicyTerminatesScriptProcessGroup(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "run.sh")
	mustWrite(t, path, "#!/bin/sh\nsleep 30 &\necho $! > child.pid\nwait\n")
	definition := rootletinstance.Definition{
		Kind:  "script-service",
		Setup: rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}},
		Process: rootletinstance.Process{
			Family: rootletinstance.FamilyScript,
			Script: &rootletinstance.ScriptProcess{Unix: stringPointerIfSet("run.sh"), Args: []string{}},
			Stop:   rootletinstance.StopPolicy{Method: "kill"},
		},
	}
	saveLocalDefinition(t, root, definition, rootletinstance.LocalState{})
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	childPath := filepath.Join(root, "child.pid")
	deadline := time.Now().Add(time.Second)
	var childPID int
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(childPath)
		if readErr == nil {
			childPID, err = strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatalf("parse child PID: %v", err)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatal("script did not record its child PID")
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	waitForOffline(t, manager)
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		err = syscall.Kill(childPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("script child PID %d remained after process-group kill (last error: %v)", childPID, err)
}

func TestNaturalLeaderExitReapsOwnedDescendantBeforeOffline(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "bin", "server")
	mustWrite(t, executable, "#!/bin/sh\nsleep 300 </dev/null >/dev/null 2>&1 &\nprintf '%s\\n' $! > child.pid\nexit 0\n")
	if err := os.Chmod(executable, 0o700); err != nil {
		t.Fatal(err)
	}
	definition := localExecDefinition("bin/server", "unused")
	definition.Process.Stop = rootletinstance.StopPolicy{Method: "kill"}
	saveLocalDefinition(t, root, definition, rootletinstance.LocalState{})
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	childPath := filepath.Join(root, "child.pid")
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(childPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("leader did not record descendant PID")
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitForOffline(t, manager)
	child, err := strconv.Atoi(strings.TrimSpace(readTestFile(t, childPath)))
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		err = syscall.Kill(child, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("owned descendant %d survived leader exit: %v", child, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
