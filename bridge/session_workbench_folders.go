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
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	workbenchFolderFile     = "session-workbench-folders-v1.json"
	workbenchFolderLock     = "session-workbench-folders-v1.lock"
	workbenchFolderMaxBytes = 4 << 20
)

// Folders organize Harbor's saved records, not client conversations, projects
// or paths. A missing association is Unfiled. One record has at most one folder.
type workbenchFolders struct {
	Names     []string
	ByID      map[string]string
	Revision  uint64
	dissolved *workbenchDissolvedFolder
}

type workbenchDissolvedFolder struct {
	Name     string   `json:"name"`
	IDs      []string `json:"ids"`
	Revision uint64   `json:"revision"`
}

type workbenchFolderDocument struct {
	Version   int                       `json:"version"`
	Names     []string                  `json:"names"`
	ByID      map[string]string         `json:"by_id"`
	Revision  uint64                    `json:"revision"`
	Dissolved *workbenchDissolvedFolder `json:"last_dissolved,omitempty"`
}

func emptyWorkbenchFolders() workbenchFolders {
	return workbenchFolders{Names: []string{}, ByID: map[string]string{}}
}

func workbenchFoldName(name string) string {
	return norm.NFC.String(cases.Fold().String(name))
}

func workbenchFolderName(input string) (string, error) {
	if !utf8.ValidString(input) || strings.ContainsRune(input, '/') ||
		strings.IndexFunc(input, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
		}) >= 0 {
		return "", errors.New("folder names cannot contain /, control characters, or bidirectional controls")
	}
	name := norm.NFC.String(strings.TrimSpace(input))
	folded := workbenchFoldName(name)
	if utf8.RuneCountInString(name) > 40 || folded == "unfiled" || folded == "all folders" ||
		strings.IndexFunc(name, func(r rune) bool {
			return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
		}) < 0 {
		return "", errors.New("use 1–40 readable characters; Unfiled and All folders are reserved")
	}
	return name, nil
}

func workbenchFolderMembers(f workbenchFolders, name string) []string {
	out := []string{}
	if name == "" {
		return out
	}
	for id, folder := range f.ByID {
		if folder == name {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func workbenchFolderIDs(input []string) ([]string, error) {
	ids := append([]string{}, input...)
	slices.Sort(ids)
	for i, id := range ids {
		if !validID(id) || (i != 0 && ids[i-1] == id) {
			return nil, errors.New("duplicate or invalid reviewed record ID")
		}
	}
	return ids, nil
}

func validateWorkbenchFolders(f workbenchFolders) error {
	if f.Names == nil || f.ByID == nil {
		return errors.New("invalid folder index sections")
	}
	byName := make(map[string]bool, len(f.Names))
	names := make(map[string]bool, len(f.Names))
	for _, n := range f.Names {
		canonical, err := workbenchFolderName(n)
		folded := workbenchFoldName(n)
		if err != nil || canonical != n || byName[folded] {
			return errors.New("invalid or duplicate folder name in index")
		}
		byName[folded], names[n] = true, true
	}
	for id, n := range f.ByID {
		if !validID(id) || !names[n] {
			return errors.New("invalid folder membership in index")
		}
	}
	if u := f.dissolved; u != nil {
		name, err := workbenchFolderName(u.Name)
		ids, idErr := workbenchFolderIDs(u.IDs)
		if err != nil || idErr != nil || name != u.Name || byName[workbenchFoldName(name)] ||
			u.Revision == 0 || u.Revision != f.Revision || !slices.Equal(ids, u.IDs) {
			return errors.New("invalid folder undo receipt")
		}
		for _, id := range ids {
			if f.ByID[id] != "" {
				return errors.New("folder undo receipt contains a filed record")
			}
		}
	}
	return nil
}

func readWorkbenchFolders(root string) (workbenchFolders, error) {
	if !filepath.IsAbs(root) {
		return workbenchFolders{}, errors.New("folder index requires an absolute Harbor state root")
	}
	f, err := openPrivateRegularReadOnly(filepath.Join(root, workbenchFolderFile), workbenchFolderMaxBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return emptyWorkbenchFolders(), nil
		}
		return workbenchFolders{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, workbenchFolderMaxBytes+1))
	if err != nil {
		return workbenchFolders{}, err
	}
	if len(raw) > workbenchFolderMaxBytes || !utf8.Valid(raw) {
		return workbenchFolders{}, errors.New("invalid folder index bytes; left untouched")
	}
	var doc workbenchFolderDocument
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&doc) != nil || d.Decode(new(any)) != io.EOF || doc.Version != 1 || doc.Revision == 0 {
		return workbenchFolders{}, errors.New("unsupported or damaged folder index; left untouched")
	}
	x := workbenchFolders{Names: doc.Names, ByID: doc.ByID, Revision: doc.Revision, dissolved: doc.Dissolved}
	if err := validateWorkbenchFolders(x); err != nil {
		return workbenchFolders{}, err
	}
	slices.Sort(x.Names)
	return x, nil
}

// One mutation lock protects the checked projection and persists only when
// changed. A caller combining it with labels or record deletion must take this
// folder lock first, then the label lock, then the existing session lock. If it
// commits to another store and the index write subsequently fails, it must
// report real partial success rather than retrying the other store.
func withWorkbenchFolderIndex(root string, fn func(*workbenchFolders) (changed bool, err error)) (workbenchFolders, error) {
	if !filepath.IsAbs(root) {
		return workbenchFolders{}, errors.New("folder index requires an absolute Harbor state root")
	}
	if err := ensureHome(root); err != nil {
		return workbenchFolders{}, err
	}
	lock, err := openRestoreLock(filepath.Join(root, workbenchFolderLock), true)
	if err != nil {
		return workbenchFolders{}, err
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = waitProfileFlock(ctx, lock, syscall.LOCK_EX); err != nil {
		return workbenchFolders{}, err
	}
	f, err := readWorkbenchFolders(root)
	if err != nil {
		return workbenchFolders{}, err
	}
	if f.Revision == ^uint64(0) {
		return workbenchFolders{}, errors.New("folder index revision exhausted")
	}
	changed, err := fn(&f)
	if err != nil {
		return workbenchFolders{}, err
	}
	if !changed {
		return f, nil
	}
	f.Revision++
	if f.dissolved != nil && f.dissolved.Revision != f.Revision {
		f.dissolved = nil
	}
	if err = validateWorkbenchFolders(f); err != nil {
		return workbenchFolders{}, err
	}
	slices.Sort(f.Names)
	doc := workbenchFolderDocument{Version: 1, Names: f.Names, ByID: f.ByID, Revision: f.Revision, Dissolved: f.dissolved}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return workbenchFolders{}, err
	}
	if len(raw)+1 > workbenchFolderMaxBytes {
		return workbenchFolders{}, errors.New("folder index is full")
	}
	if err = writePrivate(filepath.Join(root, workbenchFolderFile), append(raw, '\n')); err != nil {
		return workbenchFolders{}, err
	}
	return f, nil
}

func createWorkbenchFolder(root, name string) (workbenchFolders, error) {
	canonical, err := workbenchFolderName(name)
	if err != nil {
		return workbenchFolders{}, err
	}
	return withWorkbenchFolderIndex(root, func(f *workbenchFolders) (bool, error) {
		for _, n := range f.Names {
			if workbenchFoldName(n) == workbenchFoldName(canonical) {
				return false, errors.New("a folder already has that name")
			}
		}
		f.Names = append(f.Names, canonical)
		return true, nil
	})
}

// Folder membership is a local Harbor-only operation. Confirm that saved
// records still exist; do not poll a native client or change its lifecycle.
// Folder writes and batch removals coordinate on the same outer index lock.
func requireWorkbenchFolderRecords(root string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	records, ok := readAllSessionRecordsReadOnly(root)
	if !ok {
		return errors.New("saved session index unavailable; refresh and review again")
	}
	present := make(map[string]int, len(records))
	for _, record := range records {
		present[record.ID]++
	}
	for _, id := range ids {
		if present[id] != 1 {
			return fmt.Errorf("saved record %s is missing or ambiguous; no folders changed", id)
		}
	}
	return nil
}

func assignWorkbenchFolder(root string, targets []sessionView, expected map[string]string, to string) (workbenchFolders, error) {
	rawIDs := make([]string, 0, len(targets))
	for _, target := range targets {
		if target.External {
			return workbenchFolders{}, errors.New("external observations cannot be filed")
		}
		rawIDs = append(rawIDs, target.ID)
	}
	ids, err := workbenchFolderIDs(rawIDs)
	if err != nil {
		return workbenchFolders{}, err
	}
	if len(ids) == 0 {
		return workbenchFolders{}, errors.New("no reviewed records to file")
	}
	return withWorkbenchFolderIndex(root, func(f *workbenchFolders) (bool, error) {
		if to != "" && !slices.Contains(f.Names, to) {
			return false, errors.New("destination folder changed; review again")
		}
		changed := false
		for _, id := range ids {
			if f.ByID[id] != expected[id] {
				return false, errors.New("folder membership changed; review again")
			}
			changed = changed || f.ByID[id] != to
		}
		if !changed {
			return false, nil
		}
		if e := requireWorkbenchFolderRecords(root, ids); e != nil {
			return false, e
		}
		for _, id := range ids {
			if to == "" {
				delete(f.ByID, id)
			} else {
				f.ByID[id] = to
			}
		}
		return true, nil
	})
}

func dissolveWorkbenchFolder(root, name string, reviewedIDs []string) (workbenchFolders, error) {
	ids, err := workbenchFolderIDs(reviewedIDs)
	if err != nil {
		return workbenchFolders{}, err
	}
	return withWorkbenchFolderIndex(root, func(f *workbenchFolders) (bool, error) {
		i := slices.Index(f.Names, name)
		if i < 0 || !slices.Equal(workbenchFolderMembers(*f, name), ids) {
			return false, errors.New("folder or its members changed; review again")
		}
		f.Names = slices.Delete(f.Names, i, i+1)
		for _, id := range ids {
			delete(f.ByID, id)
		}
		f.dissolved = &workbenchDissolvedFolder{Name: name, IDs: ids, Revision: f.Revision + 1}
		return true, nil
	})
}

// Undo is exactly the last committed dissolution. It never recreates a
// deleted session, moves a newly assigned member, or reuses a recreated name.
func restoreWorkbenchFolder(root, name string, reviewedIDs []string, expectedRevision uint64) (workbenchFolders, error) {
	ids, err := workbenchFolderIDs(reviewedIDs)
	if err != nil {
		return workbenchFolders{}, err
	}
	return withWorkbenchFolderIndex(root, func(f *workbenchFolders) (bool, error) {
		u := f.dissolved
		if u == nil || f.Revision != expectedRevision || u.Name != name || !slices.Equal(u.IDs, ids) {
			return false, errors.New("folder changed since dissolution; cannot undo")
		}
		if err := requireWorkbenchFolderRecords(root, ids); err != nil {
			return false, err
		}
		f.dissolved = nil
		f.Names = append(f.Names, name)
		for _, id := range ids {
			f.ByID[id] = name
		}
		return true, nil
	})
}
