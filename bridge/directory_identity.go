package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// openVerifiedDirectory opens path without following a final symlink, confirms
// the full path contains no symlink components, and verifies the opened file
// descriptor refers to the exact directory observed at path. When searchOnly is
// true, it opens the directory for traversal/metadata only (O_EXEC on Darwin,
// O_PATH on Linux) so search-only (+x, non-readable) project directories work.
func openVerifiedDirectory(path string, searchOnly bool) (*os.File, *syscall.Stat_t, os.FileInfo, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, nil, nil, errors.New("path is not clean and absolute")
	}
	flags := syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	if searchOnly {
		flags = directorySearchOpenFlags()
	}
	fd, err := syscall.Open(path, flags, 0)
	if err != nil {
		return nil, nil, nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	finfo, err := f.Stat()
	if err != nil || !finfo.IsDir() {
		_ = f.Close()
		return nil, nil, nil, errors.New("opened descriptor is not a directory")
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != path {
		_ = f.Close()
		return nil, nil, nil, errors.New("directory path contains symlinks")
	}
	linfo, err := os.Lstat(path)
	if err != nil || !linfo.IsDir() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, nil, nil, errors.New("directory changed during verification")
	}
	stat, ok := finfo.Sys().(*syscall.Stat_t)
	if !ok || stat.Ino == 0 {
		_ = f.Close()
		return nil, nil, nil, errors.New("directory inode unavailable")
	}
	return f, stat, finfo, nil
}

// directoryIdentityFromFD builds a reboot-stable directory identity from an
// already-verified open directory descriptor so the filesystem identifier and
// inode always come from the same kernel object. It falls back to "ino:<ino>"
// only when the underlying filesystem genuinely exposes no persistent volume ID;
// unexpected syscall errors fail closed instead of recording a degraded form.
func directoryIdentityFromFD(fd int, stat *syscall.Stat_t) (string, error) {
	if stat == nil || stat.Ino == 0 {
		return "", errors.New("directory inode unavailable")
	}
	fsID, err := stableFilesystemIdentityFromFD(fd, stat)
	if err != nil {
		return "", err
	}
	if fsID != "" {
		return fmt.Sprintf("%s:%d", fsID, stat.Ino), nil
	}
	return fmt.Sprintf("ino:%d", stat.Ino), nil
}

// directoryIdentityMatches compares a persisted directory identity against a
// freshly observed one. New identities require exact equality; legacy
// "<st_dev>:<st_ino>" records remain accepted when the directory inode still
// matches so existing profiles and sessions survive OS updates without mutating
// persisted state on read.
func directoryIdentityMatches(recorded, current string) bool {
	if recorded == "" || current == "" {
		return false
	}
	currentIno, ok := parseDirectoryInode(current)
	if !ok {
		return false
	}
	if recorded == current {
		return true
	}
	_, legacyIno, ok := parseLegacyDirectoryIdentity(recorded)
	if !ok {
		return false
	}
	return legacyIno == currentIno
}

func validVolumeToken(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

func parseDirectoryInode(identity string) (uint64, bool) {
	if _, ino, ok := parseLegacyDirectoryIdentity(identity); ok {
		return ino, true
	}
	if rest, ok := strings.CutPrefix(identity, "ino:"); ok {
		return parsePositiveUint(rest)
	}
	for _, prefix := range []string{"vol:", "fsid:"} {
		rest, ok := strings.CutPrefix(identity, prefix)
		if !ok {
			continue
		}
		fsPart, inoPart, ok := strings.Cut(rest, ":")
		if !ok || !validVolumeToken(fsPart) {
			return 0, false
		}
		return parsePositiveUint(inoPart)
	}
	return 0, false
}

func parseLegacyDirectoryIdentity(identity string) (uint64, uint64, bool) {
	devPart, inoPart, ok := strings.Cut(identity, ":")
	if !ok || strings.Contains(inoPart, ":") {
		return 0, 0, false
	}
	dev, ok := parsePositiveUint(devPart)
	if !ok {
		return 0, 0, false
	}
	ino, ok := parsePositiveUint(inoPart)
	if !ok {
		return 0, 0, false
	}
	return dev, ino, true
}

func parsePositiveUint(raw string) (uint64, bool) {
	if raw == "" {
		return 0, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || v == 0 {
		return 0, false
	}
	return v, true
}
