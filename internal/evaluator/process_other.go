//go:build !linux && !darwin

package evaluator

import "os/exec"

func configureProcess(_ *exec.Cmd) {}
