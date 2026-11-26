//go:build !windows

package process

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/tassis/rootlet/internal/server"
)

func TestStartFailureAndOwnershipAttachmentFailure(t *testing.T) {
	root := t.TempDir()
	if handle, err := Start(server.LaunchSpec{Command: filepath.Join(root, "missing"), Dir: root}, nil); err == nil || handle != nil {
		t.Fatalf("missing executable = %#v, %v", handle, err)
	}
	failure := errors.New("ownership attach failed")
	pid := 0
	handle, err := start(server.LaunchSpec{Command: "sleep", Args: []string{"300"}, Dir: root}, nil, func(cmd *exec.Cmd) (preparationProcess, error) {
		pid = cmd.Process.Pid
		return preparationProcess{}, failure
	})
	if handle != nil || !errors.Is(err, failure) {
		t.Fatalf("attach failure = %#v, %v", handle, err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("failed ownership left process %d alive: %v", pid, err)
	}
}

func TestHandleOwnsInputWaitAndSignal(t *testing.T) {
	root := t.TempDir()
	handle, err := Start(server.LaunchSpec{Command: "sh", Args: []string{"-c", "read value; printf '%s' \"$value\" > result"}, Dir: root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if handle.PID() <= 0 {
		t.Fatal("missing PID")
	}
	if _, err := handle.Input.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if exit, cleanup := handle.Wait(); exit != nil || cleanup != nil {
		t.Fatalf("wait = %v, %v", exit, cleanup)
	}
	data, err := os.ReadFile(filepath.Join(root, "result"))
	if err != nil || strings.TrimSpace(string(data)) != "hello" {
		t.Fatalf("process input = %q, %v", data, err)
	}
	if err := handle.Signal(true); err != nil {
		t.Fatalf("signal after cleanup = %v", err)
	}
}
