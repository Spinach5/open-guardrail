//go:build !linux && !darwin

package localdaemon

import (
	"os"
	"os/exec"
)

func detach(_ *exec.Cmd)                  {}
func terminate(process *os.Process) error { return process.Kill() }
