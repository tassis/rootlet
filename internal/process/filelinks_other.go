//go:build !aix && !darwin && !dragonfly && !freebsd && !illumos && !linux && !netbsd && !openbsd && !solaris && !windows

package process

import (
	"errors"
	"os"
)

func finalTargetHasMultipleLinks(_ string, _ os.FileInfo) (bool, error) {
	return false, errors.New("final-target hardlink validation is unavailable on this platform")
}
