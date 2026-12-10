package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkbenchLayoutPersistAndRecover(t *testing.T) {
	root := filepath.Join(t.TempDir(), "owned")
	if got, err := readWorkbenchLayout(root); got != workbenchLayoutFacet || err != nil {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reading defaults created state", err)
	}
	for _, want := range []workbenchLayout{workbenchLayoutFacetPreview, workbenchLayoutLens, workbenchLayoutInbox, workbenchLayoutJournal, workbenchLayoutFacet} {
		if err := writeWorkbenchLayout(root, want); err != nil {
			t.Fatal(err)
		}
		if got, err := readWorkbenchLayout(root); got != want || err != nil {
			t.Fatalf("fresh read: %q %v, want %q", got, err, want)
		}
	}
	pref := filepath.Join(root, "session-workbench-layout.json")
	before := []byte(`{"version":1,"layout":"not-a-layout"}`)
	if err := os.WriteFile(pref, before, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := readWorkbenchLayout(root); got != workbenchLayoutFacet || err == nil || !strings.Contains(err.Error(), "session-workbench-layout.json") {
		t.Fatal(got, err)
	}
	after, err := os.ReadFile(pref)
	if err != nil || string(after) != string(before) {
		t.Fatal("fallback rewrote preference", err)
	}
	if err := writeWorkbenchLayout(root, workbenchLayout("bogus")); err == nil {
		t.Fatal("unknown layout persisted")
	}
	if err := writeWorkbenchLayout(root, workbenchLayoutLens); err != nil {
		t.Fatal(err)
	}
	if got, err := readWorkbenchLayout(root); got != workbenchLayoutLens || err != nil {
		t.Fatal(got, err)
	}
}

func TestWorkbenchLayoutPickerPreviewsWithoutApplying(t *testing.T) {
	p := newWorkbenchLayoutPicker(workbenchLayoutInbox)
	if choice, accepted, closed := p.key("5"); choice != workbenchLayoutInbox || accepted || closed {
		t.Fatal(choice, accepted, closed)
	}
	if got := p.page(57, 24).view(); !strings.Contains(got, "Inbox (current)") || !strings.Contains(got, "Work Journal") || !strings.Contains(got, "Use layout") {
		t.Fatal(got)
	}
	if choice, accepted, closed := p.key("esc"); choice != workbenchLayoutInbox || accepted || !closed {
		t.Fatal(choice, accepted, closed)
	}
	p = newWorkbenchLayoutPicker(workbenchLayoutInbox)
	if _, accepted, closed := p.click("layout:lens"); accepted || closed {
		t.Fatal("unfocused row click applied")
	}
	if choice, accepted, closed := p.click("layout:lens"); choice != workbenchLayoutLens || !accepted || !closed {
		t.Fatal(choice, accepted, closed)
	}
	p = newWorkbenchLayoutPicker(workbenchLayoutFacet)
	p.key("5")
	if choice, accepted, closed := p.key("enter"); choice != workbenchLayoutJournal || !accepted || !closed {
		t.Fatal(choice, accepted, closed)
	}
}

func TestWorkbenchLayoutAndJournalRefuseSymlinks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "owned")
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "unrelated")
	if err := os.WriteFile(other, []byte("unrelated content"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"session-workbench-layout.json", "session-workbench-journal.json"} {
		if err := os.Symlink(other, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := readWorkbenchLayout(root); got != workbenchLayoutFacet || err == nil {
		t.Fatal(got, err)
	}
	if err := writeWorkbenchLayout(root, workbenchLayoutLens); err == nil {
		t.Fatal("overwrote an unsafe preference target")
	}
	if _, err := readWorkbenchJournal(root); err == nil {
		t.Fatal("read an unsafe journal target")
	}
	if _, err := editWorkbenchJournal(root, []workbenchIntent{workbenchIntentFixture(1, "sample")}, nil); err == nil {
		t.Fatal("overwrote an unsafe journal target")
	}
	data, err := os.ReadFile(other)
	if err != nil || string(data) != "unrelated content" {
		t.Fatal(data, err)
	}
}

func TestWorkbenchLayoutPickerPreviewPreset(t *testing.T) {
	p := newWorkbenchLayoutPicker(workbenchLayoutFacet)
	if got, accepted, closed := p.key("2"); got != workbenchLayoutFacet || accepted || closed {
		t.Fatal(got, accepted, closed)
	}
	got, accepted, closed := p.key("enter")
	if got != workbenchLayoutFacetPreview || !accepted || !closed {
		t.Fatal(got, accepted, closed)
	}
	root := filepath.Join(t.TempDir(), "workbench")
	if err := writeWorkbenchLayout(root, got); err != nil {
		t.Fatal(err)
	}
	if reopened, err := readWorkbenchLayout(root); reopened != workbenchLayoutFacetPreview || err != nil {
		t.Fatal(reopened, err)
	}
}
