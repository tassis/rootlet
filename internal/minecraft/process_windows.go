//go:build windows

package minecraft

import (
	"errors"
	"os/exec"
)

func configureManagedProcess(*exec.Cmd) {}

func signalManagedProcess(command *exec.Cmd, force bool) error {
	if command == nil || command.Process == nil {
		return nil
	}
	if force {
		return command.Process.Kill()
	}
	return errors.New("graceful process termination is not supported on Windows")
}
