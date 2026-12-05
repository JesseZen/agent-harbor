package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The account command and the MCP callback run in different processes. Share
// one counter per run so a render can reject old quota with a memory load.
type statusLineAccountGeneration []byte

func openStatusLineAccountGeneration(root, workspace, sessionID, runToken string, readOnly bool) (statusLineAccountGeneration, error) {
	path, err := codexStatusSnapshotPath(root, workspace, sessionID, runToken)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".account", os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const size = 8
	if !info.Mode().IsRegular() || (info.Size() != 0 && info.Size() != size) {
		return nil, errors.New("invalid Harbor status line account counter")
	}
	if info.Size() == 0 {
		if err := f.Truncate(size); err != nil {
			return nil, err
		}
	}
	protection := unix.PROT_READ
	if !readOnly {
		protection |= unix.PROT_WRITE
	}
	data, err := unix.Mmap(int(f.Fd()), 0, size, protection, unix.MAP_SHARED)
	if err != nil {
		return nil, err
	}
	counter := statusLineAccountGeneration(data)
	if readOnly {
		counter.load()
	}
	return counter, nil
}

func (g statusLineAccountGeneration) load() uint64 {
	if g == nil {
		return 0
	}
	return atomic.LoadUint64((*uint64)(unsafe.Pointer(&g[0])))
}

func (g statusLineAccountGeneration) store(epoch uint64) {
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&g[0])), epoch)
}

// The caller holds the Profile lock. An odd counter masks quota until Harbor
// verifies the selected login in this run's App Server.
func beginStatusLineAccountChange(sessions []session, codexHome string) (func([]accountSessionOutcome), error) {
	type runCounter struct {
		id         string
		generation statusLineAccountGeneration
		wasPending bool
	}
	var counters []runCounter
	finish := func(outcomes []accountSessionOutcome, authUnchanged bool) {
		for _, run := range counters {
			if (authUnchanged && !run.wasPending) || slices.ContainsFunc(outcomes, func(outcome accountSessionOutcome) bool {
				return outcome.ID == run.id && outcome.State == "switched"
			}) {
				run.generation.store(run.generation.load() + 1)
			}
			_ = unix.Munmap(run.generation)
		}
	}
	for _, s := range sessions {
		if !harborStatusLineSelected(s) || (s.Mode != "local" && !joinedCodex(s)) {
			continue
		}
		root, err := bridgeHome()
		if err != nil {
			finish(nil, false)
			return nil, err
		}
		counter, err := openStatusLineAccountGeneration(root, sessionWorkspaceID(s), s.ID, s.RunToken, false)
		if err != nil {
			finish(nil, false)
			return nil, err
		}
		counters = append(counters, runCounter{id: s.ID, generation: counter})
	}
	if len(counters) == 0 {
		return func([]accountSessionOutcome) {}, nil
	}
	authBefore, _ := readCodexAuthFingerprint(codexHome)
	for i := range counters {
		run := &counters[i]
		generation := run.generation.load()
		run.wasPending = generation%2 != 0
		run.generation.store((generation + 1) | 1)
	}
	return func(outcomes []accountSessionOutcome) {
		authAfter, _ := readCodexAuthFingerprint(codexHome)
		finish(outcomes, authBefore == authAfter)
	}, nil
}
