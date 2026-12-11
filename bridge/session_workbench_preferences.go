package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type workbenchLayout string

const (
	workbenchLayoutFacet        workbenchLayout = "facet"
	workbenchLayoutFacetPreview workbenchLayout = "facet-preview"
	workbenchLayoutLens         workbenchLayout = "lens"
	workbenchLayoutInbox        workbenchLayout = "inbox"
	workbenchLayoutJournal      workbenchLayout = "journal"

	workbenchLayoutFile = "session-workbench-layout.json"
)

func (l workbenchLayout) valid() bool {
	switch l {
	case workbenchLayoutFacet, workbenchLayoutFacetPreview, workbenchLayoutLens, workbenchLayoutInbox, workbenchLayoutJournal:
		return true
	}
	return false
}

type workbenchLayoutDocument struct {
	Version int             `json:"version"`
	Layout  workbenchLayout `json:"layout"`
}

// Missing and unreadable preferences both give callers a usable default. A
// read never rewrites a bad preference, and the error distinguishes it from a
// normal first launch. No choices, marks or approvals share this document.
func readWorkbenchLayout(root string) (workbenchLayout, error) {
	var doc workbenchLayoutDocument
	present, err := readWorkbenchDocument(root, workbenchLayoutFile, 4096, &doc)
	if err != nil || !present {
		return workbenchLayoutFacet, err
	}
	if doc.Version != 1 || !doc.Layout.valid() {
		return workbenchLayoutFacet, fmt.Errorf("%s: invalid version or layout; using Facet Desk", workbenchLayoutFile)
	}
	return doc.Layout, nil
}

func writeWorkbenchLayout(root string, layout workbenchLayout) error {
	if !layout.valid() {
		return errors.New("choose one of the listed Sessions layouts")
	}
	return updateWorkbenchDocument(root, workbenchLayoutFile, func(path string) error {
		// An explicit Settings choice may replace corrupt bytes in the preference
		// file. Never replace a symlink, device, or non-private file.
		if st, err := os.Lstat(path); err == nil {
			if !privateWorkbenchFile(st) {
				return fmt.Errorf("%s is not a private regular file", workbenchLayoutFile)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return writeWorkbenchDocument(path, workbenchLayoutDocument{Version: 1, Layout: layout})
	})
}

// Helpers shared by the two local leaves. Reads are snapshots of atomic
// replacements; edits serialize only writers of the same document.
func privateWorkbenchFile(st os.FileInfo) bool {
	return st.Mode().IsRegular() && st.Mode().Perm()&0077 == 0
}
func readWorkbenchDocument(root, name string, limit int, target any) (bool, error) {
	if !filepath.IsAbs(root) {
		return false, errors.New("Sessions state directory must be absolute")
	}
	f, err := os.OpenFile(filepath.Join(root, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", name, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, fmt.Errorf("inspect %s: %w", name, err)
	}
	if !privateWorkbenchFile(st) {
		return false, fmt.Errorf("%s is not a private regular file", name)
	}
	if st.Size() > int64(limit) {
		return false, fmt.Errorf("%s exceeds its size limit", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit+1)))
	if err != nil {
		return false, fmt.Errorf("read %s: %w", name, err)
	}
	if len(raw) > limit {
		return false, fmt.Errorf("%s exceeds its size limit", name)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(target) != nil || dec.Decode(new(any)) != io.EOF {
		return false, fmt.Errorf("%s is not a valid document", name)
	}
	return true, nil
}
func updateWorkbenchDocument(root, name string, fn func(path string) error) error {
	if !filepath.IsAbs(root) {
		return errors.New("Sessions state directory must be absolute")
	}
	if err := ensureHome(root); err != nil {
		return err
	}
	path := filepath.Join(root, name)
	lock, err := openRestoreLock(path+".lock", true)
	if err != nil {
		return fmt.Errorf("lock %s: %w", name, err)
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := waitProfileFlock(ctx, lock, syscall.LOCK_EX); err != nil {
		return fmt.Errorf("%s is busy; retry: %w", name, err)
	}
	return fn(path)
}
func writeWorkbenchDocument(path string, doc any) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return writePrivate(path, append(data, '\n'))
}
