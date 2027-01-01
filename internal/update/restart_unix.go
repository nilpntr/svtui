//go:build !windows

package update

import (
	"os"
	"syscall"
)

// Restart replaces the current process image with the newly updated binary.
func Restart(path string, args []string) error {
	return syscall.Exec(path, append([]string{path}, args...), os.Environ())
}
