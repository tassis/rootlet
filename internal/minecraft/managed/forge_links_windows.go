//go:build windows

package managed

import (
	"os"
	"syscall"
)

func forgeHasMultipleLinks(path string, _ os.FileInfo) (bool, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	handle, err := syscall.CreateFile(
		name,
		syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return false, err
	}
	defer syscall.CloseHandle(handle)
	var details syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &details); err != nil {
		return false, err
	}
	return details.NumberOfLinks > 1, nil
}

func validateForgeLinkSupport() error { return nil }
