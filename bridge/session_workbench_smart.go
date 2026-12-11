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
)

// A smart lens remembers a query and facet keys, not its current matches, any
// marked IDs, a removal review, or the chosen layout. All layouts share it.
type workbenchSmartRule struct {
	Name    string `json:"name"`
	Query   string `json:"query,omitempty"`
	Search  string `json:"session_search,omitempty"`
	Status  string `json:"status,omitempty"`
	Project string `json:"project,omitempty"`
	Tag     string `json:"tag,omitempty"`
	Folder  string `json:"folder,omitempty"`
}

const (
	workbenchSmartRulesFile    = "session-smart-rules-v1.json"
	maxWorkbenchSmartRules     = 96
	maxWorkbenchSmartRulesSize = 1 << 20
)

var (
	errWorkbenchSmartRuleExists  = errors.New("a smart lens already uses that name")
	errWorkbenchSmartRuleChanged = errors.New("smart lens changed; reopen it before editing")
)

type workbenchSmartFile struct {
	Version int                  `json:"version"`
	Rules   []workbenchSmartRule `json:"rules"`
}

func normalizeWorkbenchSmartRule(r workbenchSmartRule) (workbenchSmartRule, error) {
	// Validate before trimming so a corrupt or multiline value cannot silently
	// become an empty scope. Allow normal Unicode names and query text.
	validText := func(s string, maxRunes int) bool {
		return utf8.ValidString(s) && utf8.RuneCountInString(s) <= maxRunes && !strings.ContainsFunc(s, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c) })
	}
	if !validText(r.Name, 36) || strings.TrimSpace(r.Name) == "" {
		return r, errors.New("smart lens name must be 1–36 characters")
	}
	if !validText(r.Query, 80) {
		return r, errors.New("smart lens query must be 0–80 characters on one line")
	}
	if !validText(r.Search, sessionSearchCharLimit) {
		return r, errors.New("saved Sessions search must fit on one line")
	}
	if !validText(r.Project, 4096) {
		return r, errors.New("invalid smart lens project key")
	}
	if !validText(r.Folder, 128) {
		return r, errors.New("invalid smart lens folder key")
	}
	r.Name = strings.TrimSpace(r.Name)
	r.Query = strings.TrimSpace(r.Query)
	r.Search = strings.TrimSpace(r.Search)
	switch r.Status {
	case "", "Active", "Stopped", "Archived", "Unverified":
	default:
		return r, errors.New("invalid smart lens status")
	}
	if r.Project != "" {
		kind, key, hasKind := strings.Cut(r.Project, ":")
		if !hasKind || key == "" || strings.TrimSpace(key) == "" || kind != "id" && (kind != "dir" || !filepath.IsAbs(key) || filepath.Clean(key) != key) {
			return r, errors.New("invalid smart lens project key")
		}
	}
	if r.Folder != "" && r.Folder != "/unfiled" && (strings.TrimSpace(r.Folder) != r.Folder || strings.ContainsAny(r.Folder, "/\\")) {
		return r, errors.New("invalid smart lens folder key")
	}
	if r.Tag != "" {
		tag, err := facetTagValue(r.Tag)
		if err != nil {
			return r, err
		}
		r.Tag = tag
	}
	return r, nil
}

func workbenchSmartRuleIndex(rs []workbenchSmartRule, name string) int {
	return slices.IndexFunc(rs, func(r workbenchSmartRule) bool { return strings.EqualFold(r.Name, name) })
}
func sortWorkbenchSmartRules(rs []workbenchSmartRule) {
	slices.SortFunc(rs, func(a, b workbenchSmartRule) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}
func readWorkbenchSmartRules(root string) ([]workbenchSmartRule, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("smart lenses require an absolute state directory")
	}
	f, err := os.OpenFile(filepath.Join(root, workbenchSmartRulesFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("smart lens store must be a private regular file")
	}
	if st.Size() > maxWorkbenchSmartRulesSize {
		return nil, errors.New("smart lens store exceeds its size limit")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxWorkbenchSmartRulesSize+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxWorkbenchSmartRulesSize {
		return nil, errors.New("smart lens store exceeds its size limit")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var v workbenchSmartFile
	if err = d.Decode(&v); err != nil {
		return nil, fmt.Errorf("read smart lenses: %w", err)
	}
	if err = d.Decode(new(any)); err != io.EOF {
		return nil, errors.New("smart lens store has unexpected trailing data")
	}
	if v.Version != 1 || v.Rules == nil || len(v.Rules) > maxWorkbenchSmartRules {
		return nil, errors.New("unsupported smart lens store")
	}
	for i, r := range v.Rules {
		checked, err := normalizeWorkbenchSmartRule(r)
		if err != nil || checked != r || workbenchSmartRuleIndex(v.Rules[:i], r.Name) >= 0 {
			return nil, errors.New("smart lens store has an invalid or duplicate rule")
		}
	}
	sortWorkbenchSmartRules(v.Rules)
	return v.Rules, nil
}
func mutateWorkbenchSmartRules(root string, edit func([]workbenchSmartRule) ([]workbenchSmartRule, error)) ([]workbenchSmartRule, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("smart lenses require an absolute state directory")
	}
	if err := ensureHome(root); err != nil {
		return nil, err
	}
	lock, err := openRestoreLock(filepath.Join(root, workbenchSmartRulesFile+".lock"), true)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err = waitProfileFlock(ctx, lock, syscall.LOCK_EX); err != nil {
		return nil, err
	}
	current, err := readWorkbenchSmartRules(root)
	if err != nil {
		return nil, err
	}
	next, err := edit(slices.Clone(current))
	if err != nil {
		return nil, err
	}
	if len(next) > maxWorkbenchSmartRules {
		return nil, fmt.Errorf("up to %d smart lenses can be saved", maxWorkbenchSmartRules)
	}
	if next == nil {
		next = []workbenchSmartRule{}
	}
	sortWorkbenchSmartRules(next)
	if !slices.Equal(current, next) {
		b, err := json.Marshal(workbenchSmartFile{Version: 1, Rules: next})
		if err != nil {
			return nil, err
		}
		if len(b) > maxWorkbenchSmartRulesSize {
			return nil, errors.New("smart lens store exceeds its size limit")
		}
		if err = writePrivate(filepath.Join(root, workbenchSmartRulesFile), b); err != nil {
			return nil, err
		}
		if err = syncStateDirectory(root); err != nil {
			return nil, err
		}
	}
	return next, nil
}

// Creation never replaces a named rule accidentally, including case aliases.
func saveWorkbenchSmartRule(root string, rule workbenchSmartRule) ([]workbenchSmartRule, error) {
	var err error
	rule, err = normalizeWorkbenchSmartRule(rule)
	if err != nil {
		return nil, err
	}
	return mutateWorkbenchSmartRules(root, func(rules []workbenchSmartRule) ([]workbenchSmartRule, error) {
		if workbenchSmartRuleIndex(rules, rule.Name) >= 0 {
			return nil, errWorkbenchSmartRuleExists
		}
		return append(rules, rule), nil
	})
}

// Compare the actual saved rule captured when editing; no stale overwrite.
// Rename is safe, including a casing change, provided the new name is free.
func replaceWorkbenchSmartRule(root string, expected, next workbenchSmartRule) ([]workbenchSmartRule, error) {
	var err error
	next, err = normalizeWorkbenchSmartRule(next)
	if err != nil {
		return nil, err
	}
	return mutateWorkbenchSmartRules(root, func(rules []workbenchSmartRule) ([]workbenchSmartRule, error) {
		i := workbenchSmartRuleIndex(rules, expected.Name)
		if i < 0 || rules[i] != expected {
			return nil, errWorkbenchSmartRuleChanged
		}
		if n := workbenchSmartRuleIndex(rules, next.Name); n >= 0 && n != i {
			return nil, errWorkbenchSmartRuleExists
		}
		rules[i] = next
		return rules, nil
	})
}
func deleteWorkbenchSmartRule(root, name string) ([]workbenchSmartRule, error) {
	return removeWorkbenchSmartRule(root, strings.TrimSpace(name), nil)
}
func deleteWorkbenchSmartRuleIfCurrent(root string, expected workbenchSmartRule) ([]workbenchSmartRule, error) {
	return removeWorkbenchSmartRule(root, expected.Name, &expected)
}
func removeWorkbenchSmartRule(root, name string, expected *workbenchSmartRule) ([]workbenchSmartRule, error) {
	return mutateWorkbenchSmartRules(root, func(rules []workbenchSmartRule) ([]workbenchSmartRule, error) {
		i := workbenchSmartRuleIndex(rules, name)
		if i < 0 || expected != nil && rules[i] != *expected {
			return nil, errWorkbenchSmartRuleChanged
		}
		return slices.Delete(rules, i, i+1), nil
	})
}
