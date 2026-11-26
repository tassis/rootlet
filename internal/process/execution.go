package process

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"sync"

	"github.com/tassis/rootlet/internal/server"
)

// Handle owns a successfully attached process tree. The raw exec.Cmd is private.
// Wait must be called exactly once; Signal is safe against concurrent cleanup.
type Handle struct {
	cmd    *exec.Cmd
	owner  preparationProcess
	Input  io.WriteCloser
	mu     sync.Mutex
	closed bool
}

type StartError struct {
	Executed bool
	Cause    error
}

func (e *StartError) Error() string { return e.Cause.Error() }
func (e *StartError) Unwrap() error { return e.Cause }
func MayHaveExecuted(err error) bool {
	var start *StartError
	if errors.As(err, &start) {
		return start.Executed
	}
	return true
}

func Start(spec server.LaunchSpec, output io.Writer) (*Handle, error) {
	return start(spec, output, attachPreparationProcess)
}

func start(spec server.LaunchSpec, output io.Writer, attach func(*exec.Cmd) (preparationProcess, error)) (*Handle, error) {
	cmd := exec.Command(spec.Command, spec.Args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = spec.Dir, output, output
	configurePreparationProcess(cmd)
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, &StartError{Cause: fmt.Errorf("open server input: %w", err)}
	}
	if err := cmd.Start(); err != nil {
		_ = input.Close()
		return nil, &StartError{Cause: fmt.Errorf("start server: %w", err)}
	}
	owner, err := attach(cmd)
	if err != nil {
		_ = input.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, &StartError{Executed: MayHaveExecuted(err), Cause: fmt.Errorf("attach server process ownership: %w", err)}
	}
	return &Handle{cmd: cmd, owner: owner, Input: input}, nil
}

func (h *Handle) PID() int { return h.cmd.Process.Pid }

func (h *Handle) Signal(force bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	if runtime.GOOS == "windows" && !force {
		return errors.New("graceful process termination is not supported on Windows")
	}
	return terminatePreparationProcess(h.cmd, h.owner, force)
}

func (h *Handle) Wait() (exitError, cleanupError error) {
	exitError = h.cmd.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	cleanupError = h.owner.Close()
	if cleanupError != nil {
		cleanupError = errors.Join(cleanupError, terminatePreparationProcess(h.cmd, h.owner, true), h.owner.Close())
	}
	h.closed = true
	return exitError, cleanupError
}
