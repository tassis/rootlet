//go:build !aix && !darwin && !dragonfly && !freebsd && !illumos && !linux && !netbsd && !openbsd && !solaris && !windows

package managed

import (
	"errors"
	"os"
)

func forgeHasMultipleLinks(_ string, _ os.FileInfo) (bool, error) {
	return false, errors.New("Forge hardlink validation is unavailable on this platform")
}

func validateForgeLinkSupport() error {
	return errors.New("managed Forge preparation is unavailable without hardlink validation")
}
