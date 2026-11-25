//go:build !windows

package minecraft

import (
	"errors"
	"os/exec"
	"syscall"
)

type preparationProcess struct{ pgid int }

func configurePreparationProcess(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachPreparationProcess(command *exec.Cmd) (preparationProcess, error) {
	return preparationProcess{pgid: command.Process.Pid}, nil
}

func terminatePreparationProcess(command *exec.Cmd, process preparationProcess, force bool) error {
	if command == nil || command.Process == nil {
		return nil
	}
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	pgid := process.pgid
	if pgid == 0 {
		pgid = command.Process.Pid
	}
	err := syscall.Kill(-pgid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func (p preparationProcess) Close() error {
	if p.pgid == 0 {
		return nil
	}
	err := syscall.Kill(-p.pgid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
