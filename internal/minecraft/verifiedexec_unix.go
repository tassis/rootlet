//go:build !windows

package minecraft

import (
	"errors"
	"os/exec"
	"syscall"
)

type preparationProcess struct{}

func configurePreparationProcess(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachPreparationProcess(*exec.Cmd) (preparationProcess, error) {
	return preparationProcess{}, nil
}

func terminatePreparationProcess(command *exec.Cmd, _ preparationProcess, force bool) error {
	if command == nil || command.Process == nil {
		return nil
	}
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	err := syscall.Kill(-command.Process.Pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func (preparationProcess) Close() error { return nil }
