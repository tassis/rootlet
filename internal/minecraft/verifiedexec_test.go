//go:build !windows

package minecraft

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestVerifiedStagingExecutesOriginalBytesAfterSourceReplaceAndSymlinkSwap(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "setup.sh")
	original := []byte("#!/bin/sh\nprintf original > result\n")
	mustWrite(t, source, string(original))
	digest := fmt.Sprintf("%x", sha256.Sum256(original))
	staged, err := stageVerifiedSetupInput(context.Background(), root, "setup.sh", digest)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.sh")
	mustWrite(t, outside, "#!/bin/sh\nprintf outside > result\n")
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, source); err != nil {
		t.Fatal(err)
	}
	interpreter, err := resolveScriptInterpreter(staged.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := runPreparationCommand(context.Background(), interpreter, []string{staged.Path}, root, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readTestFile(t, filepath.Join(root, "result"))); got != "original" {
		t.Fatalf("executed bytes = %q", got)
	}
	info, err := os.Stat(staged.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("staged permissions = %o", info.Mode().Perm())
	}
	directoryInfo, err := os.Stat(filepath.Dir(staged.Path))
	if err != nil || directoryInfo.Mode().Perm() != 0o700 {
		t.Fatalf("staging directory permissions = %v, %v", directoryInfo, err)
	}
	if err := staged.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(staged.Path); !os.IsNotExist(err) {
		t.Fatalf("staged file remains after cleanup: %v", err)
	}
}

func TestVerifiedStagingRejectsChangedDigestAndEscape(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), "changed")
	if _, err := stageVerifiedSetupInput(context.Background(), root, "setup.sh", strings.Repeat("0", 64)); err == nil || !strings.Contains(err.Error(), "digest changed") {
		t.Fatalf("digest error = %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.sh")
	mustWrite(t, outside, "outside")
	if err := os.Symlink(outside, filepath.Join(root, "escape.sh")); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("outside")))
	if _, err := stageVerifiedSetupInput(context.Background(), root, "escape.sh", digest); err == nil {
		t.Fatal("staging accepted symlink escape")
	}
	mustWrite(t, filepath.Join(root, "target.sh"), "inside")
	if err := os.Symlink("target.sh", filepath.Join(root, "linked.sh")); err != nil {
		t.Fatal(err)
	}
	digest = fmt.Sprintf("%x", sha256.Sum256([]byte("inside")))
	if _, err := stageVerifiedSetupInput(context.Background(), root, "linked.sh", digest); err == nil || !strings.Contains(err.Error(), "final symlink") {
		t.Fatalf("final symlink error = %v", err)
	}
	shared := filepath.Join(t.TempDir(), "shared.sh")
	mustWrite(t, shared, "shared")
	if err := os.Link(shared, filepath.Join(root, "hardlinked.sh")); err == nil {
		digest = fmt.Sprintf("%x", sha256.Sum256([]byte("shared")))
		if _, err := stageVerifiedSetupInput(context.Background(), root, "hardlinked.sh", digest); err == nil || !strings.Contains(err.Error(), "hard links") {
			t.Fatalf("hardlink error = %v", err)
		}
	}
}

func TestVerifiedStagingHonorsPreCancelledContext(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), "setup")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := stageVerifiedSetupInput(ctx, root, "setup.sh", strings.Repeat("0", 64)); !errors.Is(err, context.Canceled) {
		t.Fatalf("stage error = %v", err)
	}
}

func TestSuccessfulPreparationReapsDaemonizedDescendant(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(root, "installer.sh")
	mustWrite(t, script, "#!/bin/sh\nsleep 300 </dev/null >/dev/null 2>&1 &\nprintf '%s\\n' $! > child.pid\nexit 0\n")
	if err := os.Chmod(script, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := runPreparationCommand(context.Background(), script, nil, root, nil); err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(readTestFile(t, filepath.Join(root, "child.pid"))))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		err = syscall.Kill(child, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("successful installer descendant %d survived ownership cleanup: %v", child, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestArgfileFinalStagingRejectsOversizedSource(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "unix_args.txt")
	mustWrite(t, path, "x")
	if err := os.Truncate(path, (8<<20)+1); err != nil {
		t.Fatal(err)
	}
	if _, err := stageFinalTarget(context.Background(), root, "unix_args.txt", nil); err == nil || !strings.Contains(err.Error(), "staging limit") {
		t.Fatalf("oversized argfile staging error = %v", err)
	}
}
