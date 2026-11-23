//go:build !windows

package java

import "os"

func replaceFile(source, target string) error {
	return os.Rename(source, target)
}
