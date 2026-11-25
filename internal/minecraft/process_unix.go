//go:build !windows

package minecraft

import (
	"errors"
	"os/exec"
	"syscall"
)

type managedProcessOwnership struct{ pgid int }

func configureManagedProcess(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachManagedProcess(command *exec.Cmd) (managedProcessOwnership, error) {
	return managedProcessOwnership{pgid: command.Process.Pid}, nil
}

func closeManagedProcessOwnership(ownership managedProcessOwnership) error {
	if ownership.pgid == 0 {
		return nil
	}
	err := syscall.Kill(-ownership.pgid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func signalManagedProcess(command *exec.Cmd, ownership managedProcessOwnership, force bool) error {
	if command == nil || command.Process == nil {
		return nil
	}
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	pgid := ownership.pgid
	if pgid == 0 {
		pgid = command.Process.Pid
	}
	err := syscall.Kill(-pgid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
