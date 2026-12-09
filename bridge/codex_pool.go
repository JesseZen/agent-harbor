package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// A generation is immutable. Its keeper owns the native child and has no pane
// environment. Every attaching runner holds a shared flock for its lifetime;
// exclusive flock is the irreversible, race-free transition to draining.
type codexPoolMember struct{ Session, Run string }
type codexPoolOwner struct {
	Generation, Directory, Socket, SocketID, BinaryID string
	Keeper, PID                                       int
}
type codexPoolKeeperSpec struct {
	Generation, Directory, Binary, CWD, BinaryID string
	Settings                                     []string
}

func poolDigestOK(key string) bool {
	_, e := hex.DecodeString(key)
	return len(key) == 64 && strings.ToLower(key) == key && e == nil
}
func poolGenerationOK(path, gen string) bool {
	return validID(gen) && filepath.IsAbs(path) && filepath.Base(path) == "generation-"+gen && poolDigestOK(filepath.Base(filepath.Dir(path))) && filepath.Base(filepath.Dir(filepath.Dir(path))) == "codex-pools-v1"
}
func (o codexPoolOwner) live() bool {
	if o.BinaryID == "" || !poolGenerationOK(o.Directory, o.Generation) || o.Keeper <= 1 || o.PID <= 1 || o.SocketID == "" || codexSocketIdentity(o.Socket) != o.SocketID {
		return false
	}
	for _, pid := range []int{o.Keeper, o.PID} {
		f, err := readProcessFacts(pid)
		if err != nil || f.Variables[codexPoolGenerationEnv] != o.Generation {
			return false
		}
	}
	return true
}

// Checking inode alone does not close the window between a pre-exec hash and
// Linux's denial of writes to running executables. Check what actually ran,
// before the keeper publishes the generation to any member.
func executingPoolImageMatches(pid int, selected *os.File, want string) bool {
	actual, err := os.Open(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return false
	}
	defer actual.Close()
	a, err := actual.Stat()
	if err != nil {
		return false
	}
	b, err := selected.Stat()
	if err != nil || !os.SameFile(a, b) {
		return false
	}
	sum, err := poolExecutableFingerprint(actual)
	return err == nil && sum == want
}

func poolReadOwner(keyDir string) (codexPoolOwner, error) {
	var o codexPoolOwner
	data, err := os.ReadFile(filepath.Join(keyDir, "current.json"))
	if err != nil {
		return o, err
	}
	if err = json.Unmarshal(data, &o); err != nil || filepath.Dir(o.Directory) != keyDir || !poolGenerationOK(o.Directory, o.Generation) {
		return o, errors.New("invalid Codex pool generation record")
	}
	return o, nil
}
func poolSharedLease(dir string, create bool) (*os.File, error) {
	f, e := openRestoreLock(filepath.Join(dir, "lease"), create)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}

var codexPoolKeeperCommand = func() (*exec.Cmd, error) {
	path, e := os.Executable()
	if e != nil {
		return nil, e
	}
	return exec.Command(path, "_codex-pool-keeper"), nil
}

func spawnPoolKeeper(ctx context.Context, spec codexPoolKeeperSpec, env []string) (codexPoolOwner, error) {
	var o codexPoolOwner
	cmd, err := codexPoolKeeperCommand()
	if err != nil {
		return o, err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return o, err
	}
	rd, wr, err := os.Pipe()
	if err != nil {
		return o, err
	}
	defer rd.Close()
	defer wr.Close()
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Stdout = wr
	cmd.Dir = spec.CWD
	cmd.Env = replaceEnvironment(env, map[string]*string{codexPoolGenerationEnv: &spec.Generation})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return o, err
	}
	_ = wr.Close()
	go func() { _ = cmd.Wait() }()
	// The parent may abandon admission; dropping its lease stops any child.
	stop := context.AfterFunc(ctx, func() { _ = rd.Close() })
	defer stop()
	if err = json.NewDecoder(io.LimitReader(rd, 1<<16)).Decode(&o); err != nil {
		return o, errors.New("Codex pool keeper exited before readiness")
	}
	if o.Keeper != cmd.Process.Pid || o.Generation != spec.Generation || o.Directory != spec.Directory || !o.live() {
		return o, errors.New("Codex pool keeper identity changed")
	}
	return o, nil
}
func runCodexPoolKeeper(args []string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var q codexPoolKeeperSpec
	if len(args) != 0 || runtime.GOOS != "linux" || json.NewDecoder(io.LimitReader(os.Stdin, 1<<20)).Decode(&q) != nil ||
		!poolGenerationOK(q.Directory, q.Generation) || q.Generation != os.Getenv(codexPoolGenerationEnv) || !filepath.IsAbs(q.Binary) || !filepath.IsAbs(q.CWD) {
		return errors.New("invalid Codex pool keeper request")
	}
	if _, err := profileDirectory(q.Directory, true); err != nil {
		return err
	}
	f, err := openRestoreLock(filepath.Join(q.Directory, "lease"), false)
	if err != nil {
		return err
	}
	defer f.Close()
	pinned, err := os.Open(q.Binary)
	if err != nil {
		return err
	}
	defer pinned.Close()
	actual, err := poolExecutableFingerprint(pinned)
	if err != nil || actual != q.BinaryID {
		return errors.New("Codex binary changed before daemon startup")
	}
	s, err := startCodexServerIn(q.Binary, q.Settings, q.CWD, os.Environ(), q.Directory, pinned)
	if err != nil {
		return err
	}
	if !executingPoolImageMatches(s.pid, pinned, q.BinaryID) {
		s.Close()
		return errors.New("Codex daemon does not execute the pinned binary")
	}
	owner := codexPoolOwner{q.Generation, q.Directory, s.socket, s.socketID, actual, os.Getpid(), s.pid}
	if err = json.NewEncoder(os.Stdout).Encode(owner); err != nil {
		s.Close()
		return err
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			s.cleanDirectory()
			return nil
		case <-ticker.C:
			e := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if e == nil {
				s.Close()
				_ = os.RemoveAll(q.Directory) // sealed: no live runner may enter this generation
				return nil
			}
			if !errors.Is(e, syscall.EWOULDBLOCK) {
				s.Close()
				return e
			}
		}
	}
}
func acquireCodexPool(ctx context.Context, root, key, binary, directory string, settings, env []string, member codexPoolMember, expected ...string) (out *ownedCodexServer, err error) {
	var id string
	switch len(expected) {
	case 0:
		_, id, err = poolBinaryIdentity(binary)
		if err != nil {
			return nil, err
		}
	case 1:
		id = expected[0]
	default:
		return nil, errors.New("ambiguous pool executable identity")
	}
	if !poolDigestOK(key) || member.Session == "" || member.Run == "" || !filepath.IsAbs(root) {
		return nil, errors.New("invalid Codex pool admission")
	}
	if _, e := profileDirectory(root, true); e != nil {
		return nil, e
	}
	base := filepath.Join(root, "codex-pools-v1")
	keyDir := filepath.Join(base, key)
	for _, dir := range []string{base, keyDir} {
		if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
			return nil, e
		}
		if _, e := profileDirectory(dir, true); e != nil {
			return nil, e
		}
	}
	gate, err := openRestoreLock(filepath.Join(keyDir, "gate"), true)
	if err != nil {
		return nil, err
	}
	defer gate.Close()
	if err = waitProfileFlock(ctx, gate, syscall.LOCK_EX); err != nil {
		return nil, err
	}
	o, err := poolReadOwner(keyDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var lease *os.File
	if err == nil && o.BinaryID != id {
		return nil, errors.New("published Codex daemon binary differs from admission")
	}
	if err == nil && !o.live() {
		// Lost permission or missing socket evidence is NOT proof a live generation died.
		f, e := readProcessFacts(o.PID)
		if !errors.Is(e, errProcessGone) && (e != nil || f.Variables[codexPoolGenerationEnv] == o.Generation) {
			return nil, errors.New("cannot safely retire the previous Codex daemon generation")
		}
	}
	if err == nil && o.live() {
		lease, err = poolSharedLease(o.Directory, false)
		if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) && !os.IsNotExist(err) {
			return nil, err
		}
		if lease != nil && !o.live() {
			lease.Close()
			lease = nil
		}
	}
	if lease == nil {
		reapCodexPoolGenerations(keyDir)
		gen, e := opaqueProfileID()
		if e != nil {
			return nil, e
		}
		dir := filepath.Join(keyDir, "generation-"+gen)
		if e = os.Mkdir(dir, 0700); e != nil {
			return nil, e
		}
		if e = os.Mkdir(filepath.Join(dir, "members"), 0700); e != nil {
			return nil, e
		}
		lease, e = poolSharedLease(dir, true)
		if e != nil {
			return nil, e
		}
		o, e = spawnPoolKeeper(ctx, codexPoolKeeperSpec{gen, dir, binary, directory, id, settings}, env)
		if e == nil {
			e = writeRestoreJSON(filepath.Join(keyDir, "current.json"), o)
		}
		if e != nil {
			lease.Close()
			return nil, e
		}
	}
	defer func() {
		if err != nil {
			lease.Close()
		}
	}()
	md, err := codexPoolHash(member)
	if err != nil {
		return nil, err
	}
	claimPath := filepath.Join(o.Directory, "members", md)
	claim, err := openRestoreLock(claimPath, true)
	if err != nil {
		return nil, err
	}
	// Repeated admission for the very same run cannot replace its witness.
	if err = syscall.Flock(int(claim.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		claim.Close()
		return nil, fmt.Errorf("Codex pool member already attached: %w", err)
	}
	cleanup := func() { _ = os.Remove(claimPath); claim.Close(); lease.Close() }
	relay, err := newCodexPoolRelay(o, binary, member)
	if err != nil {
		cleanup()
		return nil, err
	}
	return &ownedCodexServer{pid: o.PID, socket: o.Socket, socketID: o.SocketID, poolGeneration: o.Generation, poolDirectory: o.Directory,
		poolProbe: relay.probe.Addr().String(), poolTarget: relay.target.Addr().String(), member: relay, release: cleanup}, nil
}

// The Profile launch lock is held by the caller. Include pending live leases:
// a temporarily unrecorded member is not permission to reload its daemon.
func verifyCodexPoolMembers(members []session) bool {
	if len(members) == 0 {
		return false
	}
	a := members[0]
	if !poolGenerationOK(a.CodexPoolDirectory, a.CodexPoolGeneration) {
		return false
	}
	want := map[string]bool{}
	for _, s := range members {
		if s.CodexPoolGeneration != a.CodexPoolGeneration || s.CodexPoolDirectory != a.CodexPoolDirectory || s.CodexServerPID != a.CodexServerPID ||
			s.CodexServerSocket != a.CodexServerSocket || s.CodexServerSocketID != a.CodexServerSocketID || !sameProfileBinding(s.Profile, a.Profile) || !verifyCodexServer(s) {
			return false
		}
		k, _ := codexPoolHash(codexPoolMember{s.ID, s.RunToken})
		if want[k] {
			return false
		}
		want[k] = true
	}
	dir := filepath.Join(a.CodexPoolDirectory, "members")
	es, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range es {
		if !poolDigestOK(e.Name()) {
			return false
		}
		f, err := openRestoreLock(filepath.Join(dir, e.Name()), false)
		if err != nil {
			return false
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		f.Close()
		if err == nil {
			continue
		} // abandoned claim; relay died with its runner
		if !errors.Is(err, syscall.EWOULDBLOCK) || !want[e.Name()] {
			return false
		}
		delete(want, e.Name())
	}
	return len(want) == 0
}

// Under the key gate, reclaim only our own sealed generation directories.
// All native sockets, per-run relays and abandoned claims are inside them.
// Nothing here signals a process or removes a path supplied by a client.
func reapCodexPoolGenerations(keyDir string) {
	entries, err := os.ReadDir(keyDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(keyDir, entry.Name())
		gen := strings.TrimPrefix(entry.Name(), "generation-")
		if !poolGenerationOK(dir, gen) {
			continue
		}
		f, e := openRestoreLock(filepath.Join(dir, "lease"), false)
		if e != nil {
			continue
		}
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			_ = os.RemoveAll(dir)
		}
		f.Close()
	}
}
