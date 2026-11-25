//go:build windows

package minecraft

import (
	"errors"
	"os/exec"
)

type managedProcessOwnership = preparationProcess

func configureManagedProcess(command *exec.Cmd) {
	configurePreparationProcess(command)
}

func attachManagedProcess(command *exec.Cmd) (managedProcessOwnership, error) {
	return attachPreparationProcess(command)
}

func closeManagedProcessOwnership(ownership managedProcessOwnership) error {
	return ownership.Close()
}

func signalManagedProcess(command *exec.Cmd, ownership managedProcessOwnership, force bool) error {
	if command == nil || command.Process == nil {
		return nil
	}
	if force {
		return terminatePreparationProcess(command, ownership, true)
	}
	return errors.New("graceful process termination is not supported on Windows")
}
