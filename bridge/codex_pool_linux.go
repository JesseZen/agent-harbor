//go:build linux

package main

import (
	"os/exec"
	"syscall"
)

// A keeper killed without running defers must not strand a daemon. The keeper
// pins its spawning OS thread for its lifetime (Linux PR_SET_PDEATHSIG semantics).
func setPooledChildDeathSignal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
