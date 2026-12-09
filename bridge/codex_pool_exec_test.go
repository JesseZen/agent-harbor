package main

import (
	"fmt"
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
