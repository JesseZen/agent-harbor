//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	linuxExtSuperMagic      uint32 = 0xef53     // ext2/ext3/ext4: f_fsid derived from s_uuid
	linuxBtrfsSuperMagic    uint32 = 0x9123683e // btrfs: f_fsid derived from fsid ^ subvol objectid
	linuxZFSSuperMagic      uint32 = 0x2fc12fc1 // zfs: f_fsid derived from dataset GUID
	linuxBcachefsSuperMagic uint32 = 0xca451a4e // bcachefs: f_fsid derived from external UUID
	linuxXFSSuperMagic      uint32 = 0x58465342 // xfs: f_fsid derived from bd_dev (not UUID)
	linuxF2FSSuperMagic     uint32 = 0xf2f52010 // f2fs: f_fsid incorporates bd_dev
)

var linuxDiskByUUIDDir = "/dev/disk/by-uuid"

func directorySearchOpenFlags() int {
	return unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
}

// stableFilesystemIdentityFromFD resolves a reboot-stable filesystem identity
// for the open directory descriptor on Linux:
//  1. Fstatfs(fd) validates the descriptor first on every call.
//  2. Filesystems whose kernel statfs derives f_fsid directly from persistent
//     on-disk UUIDs (ext2/3/4, btrfs, zfs, bcachefs) use f_fsid directly,
//     avoiding any dependency on /dev/disk/by-uuid visibility across sandboxes
//     or PrivateDevices namespaces.
//  3. Block-backed filesystems whose statfs encodes bd_dev (XFS, F2FS) resolve
//     the persistent superblock UUID via /dev/disk/by-uuid (failing closed on
//     permission/I/O errors and falling back to "" only when /dev/disk/by-uuid
//     is absent or has no matching block device).
//  4. Other filesystems (FAT/exFAT, OverlayFS, tmpfs, FUSE) return ("", nil)
//     so device-derived or per-mount f_fsid values are never persisted.
func stableFilesystemIdentityFromFD(fd int, stat *syscall.Stat_t) (string, error) {
	var st unix.Statfs_t
	for {
		err := unix.Fstatfs(fd, &st)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		break
	}
	magic := uint32(st.Type)
	switch magic {
	case linuxExtSuperMagic, linuxBtrfsSuperMagic, linuxZFSSuperMagic, linuxBcachefsSuperMagic:
		if st.Fsid.Val[0] == 0 && st.Fsid.Val[1] == 0 {
			return "", nil
		}
		return fmt.Sprintf("fsid:%08x%08x", uint32(st.Fsid.Val[0]), uint32(st.Fsid.Val[1])), nil
	case linuxXFSSuperMagic, linuxF2FSSuperMagic:
		if stat == nil {
			return "", errors.New("directory stat unavailable")
		}
		uuid, err := linuxBlockUUIDByDev(uint64(stat.Dev))
		if err != nil {
			return "", err
		}
		if uuid != "" {
			return "vol:" + uuid, nil
		}
		return "", nil
	default:
		return "", nil
	}
}

func linuxBlockUUIDByDev(dev uint64) (string, error) {
	if dev == 0 {
		return "", nil
	}
	entries, err := os.ReadDir(linuxDiskByUUIDDir)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			return "", nil
		}
		return "", err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !validVolumeToken(name) {
			continue
		}
		info, err := os.Stat(filepath.Join(linuxDiskByUUIDDir, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		if info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
			continue
		}
		bstat, ok := info.Sys().(*syscall.Stat_t)
		if ok && uint64(bstat.Rdev) == dev {
			return strings.ToLower(name), nil
		}
	}
	return "", nil
}
