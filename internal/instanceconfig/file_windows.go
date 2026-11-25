//go:build windows

package instanceconfig

import (
	"syscall"
	"unsafe"
)

var (
	instanceKernel32   = syscall.NewLazyDLL("kernel32.dll")
	instanceMoveFileEx = instanceKernel32.NewProc("MoveFileExW")
)

func replaceFile(source, target string) error {
	sourcePointer, err := syscall.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	targetPointer, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	result, _, callErr := instanceMoveFileEx.Call(
		uintptr(unsafe.Pointer(sourcePointer)),
		uintptr(unsafe.Pointer(targetPointer)),
		0x00000001|0x00000008,
	)
	if result != 0 {
		return nil
	}
	return callErr
}

func syncDirectory(string) error {
	// MoveFileExW with MOVEFILE_WRITE_THROUGH flushes the replacement before it
	// returns. Windows does not provide the directory fsync operation used on Unix.
	return nil
}
