//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package managed

import (
	"fmt"
	"os"
	"syscall"
)

func forgeHasMultipleLinks(_ string, info os.FileInfo) (bool, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, fmt.Errorf("inspect Forge workspace link count: unsupported file metadata %T", info.Sys())
	}
	return stat.Nlink > 1, nil
}

func validateForgeLinkSupport() error { return nil }
