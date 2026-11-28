//go:build darwin

package main

import (
	"encoding/hex"
	"syscall"
	"unsafe"
)

const (
	darwinOExec                = 0x40000000 // O_EXEC (<sys/fcntl.h>): open directory for search/metadata without read permission
	darwinAttrBitMapCount      = 5
	darwinAttrCmnReturnedAttrs = 0x80000000
	darwinAttrVolInfo          = 0x80000000
	darwinAttrVolUUID          = 0x00040000
)

func directorySearchOpenFlags() int {
	return darwinOExec | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
}

type darwinAttrList struct {
	BitmapCount uint16
	Reserved    uint16
	CommonAttr  uint32
	VolAttr     uint32
	DirAttr     uint32
	FileAttr    uint32
	ForkAttr    uint32
}

type darwinAttributeSet struct {
	CommonAttr uint32
	VolAttr    uint32
	DirAttr    uint32
	FileAttr   uint32
	ForkAttr   uint32
}

type darwinVolUUIDAttrBuf struct {
	Length   uint32
	Returned darwinAttributeSet
	UUID     [16]byte
}

// stableFilesystemIdentityFromFD reads the persistent APFS/HFS+ volume UUID
// from the open directory descriptor via fgetattrlist(2). Filesystems that do
// not advertise ATTR_VOL_UUID (such as devfs) return ("", nil); unexpected
// kernel errors are propagated so callers never silently degrade to "ino:".
func stableFilesystemIdentityFromFD(fd int, _ *syscall.Stat_t) (string, error) {
	attrList := darwinAttrList{
		BitmapCount: darwinAttrBitMapCount,
		CommonAttr:  darwinAttrCmnReturnedAttrs,
		VolAttr:     darwinAttrVolInfo | darwinAttrVolUUID,
	}
	var buf darwinVolUUIDAttrBuf
	for {
		_, _, errno := syscall.Syscall6(
			syscall.SYS_FGETATTRLIST,
			uintptr(fd),
			uintptr(unsafe.Pointer(&attrList)),
			uintptr(unsafe.Pointer(&buf)),
			unsafe.Sizeof(buf),
			0,
			0,
		)
		if errno == syscall.EINTR {
			continue
		}
		if errno == syscall.ENOTSUP || errno == syscall.EOPNOTSUPP {
			return "", nil
		}
		if errno != 0 {
			return "", errno
		}
		break
	}
	headerSize := uint32(4 + unsafe.Sizeof(darwinAttributeSet{}))
	if buf.Length < headerSize || buf.Returned.CommonAttr&darwinAttrCmnReturnedAttrs == 0 {
		return "", syscall.EIO
	}
	if buf.Returned.VolAttr&darwinAttrVolUUID == 0 {
		return "", nil
	}
	if buf.Length < uint32(unsafe.Sizeof(buf)) {
		return "", syscall.EIO
	}
	var zero [16]byte
	if buf.UUID == zero {
		return "", nil
	}
	return "vol:" + hex.EncodeToString(buf.UUID[:]), nil
}
