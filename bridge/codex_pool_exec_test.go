package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Updating the installation between fingerprinting and exec must not run the
// replacement binary under the old generation. No real Codex or network call.
func TestP3ExecUsesSelectedDescriptorAfterPathReplacement(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux native image ownership")
	}
	root := t.TempDir()
	selected := filepath.Join(root, "codex")
	native, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(native, selected); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.Open(selected)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	replacement := filepath.Join(root, "update")
	if err = os.WriteFile(replacement, []byte("not a native executable\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(replacement, selected); err != nil {
		t.Fatal(err)
	}

	server, err := startCodexServerIn(selected, nil, root, []string{"HARBOR_TEST_P3_NATIVE=1"}, root, pinned)
	if err != nil {
		t.Fatalf("did not execute the selected inode: %v", err)
	}
	defer server.Close()
	live, err := os.Stat(fmt.Sprintf("/proc/%d/exe", server.pid))
	if err != nil {
		t.Fatal(err)
	}
	old, err := pinned.Stat()
	if err != nil {
		t.Fatal(err)
	}
	newFile, err := os.Stat(selected)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(old, live) || os.SameFile(newFile, live) {
		t.Fatal("executable replacement crossed generation boundary")
	}
}

func TestP3RejectsInPlaceWriteBetweenHashAndExec(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux executable ownership")
	}
	root := t.TempDir()
	self, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	src, e := os.Open(self)
	if e != nil {
		t.Fatal(e)
	}
	defer src.Close()
	path := filepath.Join(root, "codex")
	out, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = io.Copy(out, src); e != nil {
		t.Fatal(e)
	}
	if e = out.Close(); e != nil {
		t.Fatal(e)
	}
	pinned, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer pinned.Close()
	old, e := poolExecutableFingerprint(pinned)
	if e != nil {
		t.Fatal(e)
	}
	// The descriptor remains the very same inode; an installer wrote new
	// bytes before exec acquired its kernel write exclusion.
	update, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	_, e = update.WriteString("synthetic in-place update")
	if err := update.Close(); e == nil {
		e = err
	}
	if e != nil {
		t.Fatal(e)
	}
	server, e := startCodexServerIn(path, nil, root, []string{"HARBOR_TEST_P3_NATIVE=1"}, root, pinned)
	if e != nil {
		t.Fatal(e)
	}
	defer server.Close()
	if executingPoolImageMatches(server.pid, pinned, old) {
		t.Fatal("published stale digest of a changed inode")
	}
	newID, e := poolExecutableFingerprint(pinned)
	if e != nil || old == newID || !executingPoolImageMatches(server.pid, pinned, newID) {
		t.Fatalf("failed to verify actual executing image: %v", e)
	}
}
