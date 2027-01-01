//go:build windows

package update

import (
	"os"
	"os/exec"
)

// Restart launches the newly updated binary attached to the current console.
func Restart(path string, args []string) error {
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
