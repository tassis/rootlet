//go:build windows

package process

import (
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
	createSuspended                   = 0x00000004
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	createJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	setInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	terminateJobObject       = kernel32.NewProc("TerminateJobObject")
	ntdll                    = syscall.NewLazyDLL("ntdll.dll")
	ntResumeProcess          = ntdll.NewProc("NtResumeProcess")
)

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformationValue struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type preparationProcess struct {
	job syscall.Handle
}

func configurePreparationProcess(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createSuspended}
}

func attachPreparationProcess(command *exec.Cmd) (owner preparationProcess, resultErr error) {
	mayHaveResumed := false
	defer func() {
		if resultErr != nil {
			resultErr = &StartError{Executed: mayHaveResumed, Cause: resultErr}
		}
	}()
	job, _, createErr := createJobObjectW.Call(0, 0)
	if job == 0 {
		return preparationProcess{}, fmt.Errorf("CreateJobObjectW: %w", createErr)
	}
	handle := syscall.Handle(job)
	limits := jobObjectExtendedLimitInformationValue{}
	limits.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	ok, _, setErr := setInformationJobObject.Call(job, jobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
	if ok == 0 {
		syscall.CloseHandle(handle)
		return preparationProcess{}, fmt.Errorf("SetInformationJobObject: %w", setErr)
	}
	var operationErr error
	if err := command.Process.WithHandle(func(process uintptr) {
		ok, _, assignErr := assignProcessToJobObject.Call(job, process)
		if ok == 0 {
			operationErr = fmt.Errorf("AssignProcessToJobObject: %w", assignErr)
			return
		}
		mayHaveResumed = true
		status, _, _ := ntResumeProcess.Call(process)
		if status != 0 {
			operationErr = fmt.Errorf("NtResumeProcess returned status 0x%x", status)
		}
	}); err != nil {
		operationErr = err
	}
	if operationErr != nil {
		_, _, _ = terminateJobObject.Call(job, 1)
		syscall.CloseHandle(handle)
		return preparationProcess{}, operationErr
	}
	return preparationProcess{job: handle}, nil
}

func terminatePreparationProcess(_ *exec.Cmd, process preparationProcess, _ bool) error {
	ok, _, err := terminateJobObject.Call(uintptr(process.job), 1)
	if ok == 0 {
		return fmt.Errorf("TerminateJobObject: %w", err)
	}
	return nil
}

func (p preparationProcess) Close() error {
	if p.job == 0 {
		return nil
	}
	return syscall.CloseHandle(p.job)
}
