//go:build linux || darwin

package localdaemon

import (
	"os"
	"os/exec"
	"syscall"
)

func detach(command *exec.Cmd)            { command.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func terminate(process *os.Process) error { return process.Signal(syscall.SIGTERM) }
