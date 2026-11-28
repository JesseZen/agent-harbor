//go:build !darwin && !linux

package main

import "syscall"

func directorySearchOpenFlags() int {
	return syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
}

func stableFilesystemIdentityFromFD(int, *syscall.Stat_t) (string, error) {
	return "", nil
}
