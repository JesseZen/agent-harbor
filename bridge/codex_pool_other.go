//go:build !linux

package main

import "os/exec"

func setPooledChildDeathSignal(*exec.Cmd) {}
