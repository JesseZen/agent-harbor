package main

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

const (
	workbenchJournalFile  = "session-workbench-journal.json"
	workbenchJournalLimit = 4096
	workbenchJournalBytes = 4 << 20
)

// A durable intention only. ID is the Harbor record ID; Title is an untrusted
// display hint if that record cannot be found. There are deliberately no
// authorization, filters, credentials, session snapshots or action fields.
type workbenchIntent struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}
type workbenchJournalDocument struct {
	Version int               `json:"version"`
	Items   []workbenchIntent `json:"items"`
}

func workbenchJournalTitle(raw string) string {
	s := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, cleanUI(raw))
	title := []rune(strings.TrimSpace(s))
	return string(title[:min(len(title), 160)])
}
func readWorkbenchJournal(root string) ([]workbenchIntent, error) {
	var doc workbenchJournalDocument
	present, err := readWorkbenchDocument(root, workbenchJournalFile, workbenchJournalBytes, &doc)
	if err != nil || !present {
		return nil, err
	}
	if doc.Version != 1 || len(doc.Items) > workbenchJournalLimit {
		return nil, fmt.Errorf("%s: unsupported version or too many items", workbenchJournalFile)
	}
	seen := make(map[string]bool, len(doc.Items))
	for i := range doc.Items {
		item := &doc.Items[i]
		if !validID(item.ID) || seen[item.ID] {
			return nil, fmt.Errorf("%s: invalid or repeated record ID", workbenchJournalFile)
		}
		seen[item.ID] = true
		item.Title = workbenchJournalTitle(item.Title)
	}
	return doc.Items, nil
}

// Edit only by explicit add/remove. Stable order survives reopens; add is
// idempotent, and an explicitly removed ID wins over an add in the same edit.
// No session service is consulted: missing IDs remain user-visible intents.
func editWorkbenchJournal(root string, add []workbenchIntent, remove []string) ([]workbenchIntent, error) {
	if len(add) == 0 && len(remove) == 0 {
		return readWorkbenchJournal(root)
	}
	for _, item := range add {
		if !validID(item.ID) {
			return nil, fmt.Errorf("invalid Harbor record ID for Work Journal")
		}
	}
	removed := make(map[string]bool, len(remove))
	for _, id := range remove {
		if !validID(id) {
			return nil, fmt.Errorf("invalid Harbor record ID for Work Journal")
		}
		removed[id] = true
	}
	var edited []workbenchIntent
	err := updateWorkbenchDocument(root, workbenchJournalFile, func(path string) error {
		prior, err := readWorkbenchJournal(root)
		if err != nil {
			return err
		}
		edited = make([]workbenchIntent, 0, len(prior))
		pos := make(map[string]int, len(prior))
		for _, item := range prior {
			if removed[item.ID] {
				continue
			}
			pos[item.ID] = len(edited)
			edited = append(edited, item)
		}
		for _, item := range add {
			if removed[item.ID] {
				continue
			}
			item.Title = workbenchJournalTitle(item.Title)
			if index, exists := pos[item.ID]; exists {
				if item.Title != "" {
					edited[index].Title = item.Title
				}
				continue
			}
			if len(edited) >= workbenchJournalLimit {
				return fmt.Errorf("Work Journal is full (%d records); remove an intent before adding another", workbenchJournalLimit)
			}
			pos[item.ID] = len(edited)
			edited = append(edited, item)
		}
		if slices.Equal(prior, edited) {
			return nil
		}
		return writeWorkbenchDocument(path, workbenchJournalDocument{Version: 1, Items: edited})
	})
	if err != nil {
		return nil, err
	}
	return edited, nil
}
