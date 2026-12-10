package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A route URL or inherited bearer is NOT attribution. Match the exact client
// half of the established IPv4 connection to an open socket in the recorded
// Claude main process, without reading cmdlines, payloads or environments.
// Unsupported or unreadable procfs deliberately cannot authorize a write.
func claudeHookSocketOwned(pid int, remote string, localPort int) bool {
	host, port, err := net.SplitHostPort(remote)
	if err != nil || host != "127.0.0.1" || pid < 2 || localPort < 1 {
		return false
	}
	peer, err := strconv.ParseUint(port, 10, 16)
	if err != nil || peer == 0 {
		return false
	}
	root := filepath.Join("/proc", strconv.Itoa(pid))
	table, err := os.Open(filepath.Join(root, "net", "tcp"))
	if err != nil {
		return false
	}
	defer table.Close()
	src, dst := fmt.Sprintf("0100007F:%04X", peer), fmt.Sprintf("0100007F:%04X", localPort)
	var inode string
	scan := bufio.NewScanner(table)
	for scan.Scan() {
		f := strings.Fields(scan.Text())
		if len(f) > 9 && f[1] == src && f[2] == dst && f[3] == "01" {
			if inode != "" || f[9] == "0" {
				return false
			}
			inode = f[9]
		}
	}
	if scan.Err() != nil || inode == "" {
		return false
	}
	fds, err := os.ReadDir(filepath.Join(root, "fd"))
	if err != nil {
		return false
	}
	want := "socket:[" + inode + "]"
	for _, fd := range fds {
		if target, e := os.Readlink(filepath.Join(root, "fd", fd.Name())); e == nil && target == want {
			return true
		}
	}
	return false
}
