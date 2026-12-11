package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func workbenchIntentFixture(n int, title string) workbenchIntent {
	return workbenchIntent{ID: fmt.Sprintf("%032x", n), Title: title}
}
func TestWorkbenchJournalStableMembership(t *testing.T) {
	root := filepath.Join(t.TempDir(), "owned")
	a := workbenchIntentFixture(1, "Release notes")
	b := workbenchIntentFixture(2, "Release notes")
	if got, err := readWorkbenchJournal(root); len(got) != 0 || err != nil {
		t.Fatal(got, err)
	}
	if got, err := editWorkbenchJournal(root, []workbenchIntent{a, b, a}, nil); err != nil || !slices.Equal(got, []workbenchIntent{a, b}) {
		t.Fatal(got, err)
	}
	// Even a deleted or missing session may remain a durable intent. The decoder
	// has no session service and must not drop it or bless an authorization.
	got, err := readWorkbenchJournal(root)
	if err != nil || !slices.Equal(got, []workbenchIntent{a, b}) {
		t.Fatal(got, err)
	}
	if err := writeWorkbenchLayout(root, workbenchLayoutJournal); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkbenchLayout(root, workbenchLayoutLens); err != nil {
		t.Fatal(err)
	}
	got, err = readWorkbenchJournal(root)
	if err != nil || !slices.Equal(got, []workbenchIntent{a, b}) {
		t.Fatal("layout switch changed intents", got, err)
	}
	if got, err = editWorkbenchJournal(root, []workbenchIntent{a}, []string{a.ID}); err != nil || !slices.Equal(got, []workbenchIntent{b}) {
		t.Fatal(got, err)
	}
	if err := os.Chmod(filepath.Join(root, "session-workbench-journal.json"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readWorkbenchJournal(root); err == nil {
		t.Fatal("read an insecure journal")
	}
}

func TestWorkbenchJournalRejectsMalformedWithoutClobbering(t *testing.T) {
	root := filepath.Join(t.TempDir(), "owned")
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "session-workbench-journal.json")
	bodies := []string{"{bad json", `{"version":99,"items":[]}`, `{"version":1,"items":[{"id":"fake","title":"x"}]}`, `{"version":1,"items":[{"id":"00000000000000000000000000000001","approved":true}]}`, `{"version":1,"items":[]} {"anything":true}`}
	for _, body := range bodies {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readWorkbenchJournal(root); err == nil {
			t.Fatalf("accepted %q", body)
		}
		if _, err := editWorkbenchJournal(root, []workbenchIntent{workbenchIntentFixture(1, "new")}, nil); err == nil {
			t.Fatalf("overwrote %q", body)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != body {
			t.Fatalf("silent rewrite %q (%v)", data, err)
		}
	}
}

func TestWorkbenchJournalConcurrentIsolation(t *testing.T) {
	rootA := filepath.Join(t.TempDir(), "first")
	rootB := filepath.Join(t.TempDir(), "second")
	var wg sync.WaitGroup
	errors := make(chan error, 20)
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := editWorkbenchJournal(rootA, []workbenchIntent{workbenchIntentFixture(i+1, "一条中文会话")}, nil)
			errors <- err
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	list, err := readWorkbenchJournal(rootA)
	if err != nil || len(list) != 20 {
		t.Fatalf("lost committed intent: %d %v", len(list), err)
	}
	if list, err := readWorkbenchJournal(rootB); err != nil || len(list) != 0 {
		t.Fatal("different root saw journal", list, err)
	}
	before := workbenchIntentFixture(61, "context\x1b[31mX\x1b[0m\n\u202e"+strings.Repeat("字", 500))
	rows, err := editWorkbenchJournal(rootB, []workbenchIntent{before}, nil)
	if err != nil || len(rows) != 1 || strings.ContainsAny(rows[0].Title, "\n\x1b\u202e") || len([]rune(rows[0].Title)) > 160 {
		t.Fatal(rows, err)
	}
}
