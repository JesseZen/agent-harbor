package main

import (
	"errors"
	"fmt"
	"os"
)

const sessionsHomeFile = "session-workbench-components.json"

type sessionsHomeVisibility string

const (
	homeExpanded  sessionsHomeVisibility = "expanded"
	homeCollapsed sessionsHomeVisibility = "collapsed"
	homeHidden    sessionsHomeVisibility = "hidden"
)

type sessionsHomeComponent string

const (
	homeRightPreset  sessionsHomeComponent = "preset"
	homeRightContext sessionsHomeComponent = "context"
	homeRightPreview sessionsHomeComponent = "preview"
	homeRightBasket  sessionsHomeComponent = "basket"
	homePanelFacets  sessionsHomeComponent = "facets"
	homePanelRules   sessionsHomeComponent = "saved lenses"
	homePanelFolders sessionsHomeComponent = "folders"
	homePanelJournal sessionsHomeComponent = "journal"
)

type sessionsHomePreferences struct {
	Version   int                    `json:"version"`
	Left      sessionsHomeVisibility `json:"left"`
	Right     sessionsHomeVisibility `json:"right"`
	Search    bool                   `json:"search_pinned"`
	LeftPanel sessionsHomeComponent  `json:"left_content"`
	Panel     sessionsHomeComponent  `json:"right_content"`
}

func defaultSessionsHomePreferences() sessionsHomePreferences {
	return sessionsHomePreferences{1, homeExpanded, homeExpanded, true, homePanelFacets, homeRightPreset}
}

func (p sessionsHomePreferences) valid() bool {
	validVisibility := func(v sessionsHomeVisibility) bool {
		return v == homeExpanded || v == homeCollapsed || v == homeHidden
	}
	validPanel := func(v sessionsHomeComponent, allowPreset bool) bool {
		switch v {
		case homePanelFacets, homePanelRules, homePanelFolders, homePanelJournal, homeRightBasket, homeRightContext, homeRightPreview:
			return true
		case homeRightPreset:
			return allowPreset
		}
		return false
	}
	return p.Version == 1 && validVisibility(p.Left) && validVisibility(p.Right) && validPanel(p.LeftPanel, false) && validPanel(p.Panel, true)
}

func readSessionsHomePreferences(root string) (sessionsHomePreferences, error) {
	var p sessionsHomePreferences
	present, err := readWorkbenchDocument(root, sessionsHomeFile, 4096, &p)
	if err != nil || !present {
		return defaultSessionsHomePreferences(), err
	}
	if p.LeftPanel == "" {
		p.LeftPanel = homePanelFacets
	}
	if !p.valid() {
		return defaultSessionsHomePreferences(), fmt.Errorf("%s: invalid component layout; using defaults", sessionsHomeFile)
	}
	return p, nil
}

func writeSessionsHomePreferences(root string, p sessionsHomePreferences) error {
	if !p.valid() {
		return errors.New("invalid Sessions component layout")
	}
	return updateWorkbenchDocument(root, sessionsHomeFile, func(path string) error {
		if st, err := os.Lstat(path); err == nil {
			if !privateWorkbenchFile(st) {
				return fmt.Errorf("%s is not a private regular file", sessionsHomeFile)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return writeWorkbenchDocument(path, p)
	})
}
