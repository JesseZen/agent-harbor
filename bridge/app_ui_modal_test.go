package main

import (
	"fmt"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestConfirmModalOverlay(t *testing.T) {
	for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {25, 12}} {
		for _, mode := range []struct {
			noColor, ascii bool
		}{{}, {noColor: true}, {ascii: true}, {noColor: true, ascii: true}} {
			t.Run(fmt.Sprintf("%dx%d/no-color=%t/ascii=%t", size[0], size[1], mode.noColor, mode.ascii), func(t *testing.T) {
				setTestColorProfile(t, mode.noColor, mode.ascii)
				base := newUIPage(size[0], size[1])
				base.line(paint(fg("brand"), "New session"))
				base.hit("underneath", 1, 1, 10, 1)
				base = stampWindowControls(base, true, winCloseID)
				modal := uiConfirmModal{Title: "Unsaved changes", Body: "Discard your setup inputs and go back?",
					CancelLabel: "Keep editing", CancelID: "keep", ConfirmLabel: "Discard", ConfirmID: "discard", Danger: true}
				page := overlayConfirmModal(base, modal)
				frame := page.view()
				lines := strings.Split(ansi.Strip(frame), "\n")
				if len(lines) != size[1] || lines[0] != ansi.Strip(strings.Split(base.view(), "\n")[0]) {
					t.Fatal("overlay changed the underlying header geometry")
				}
				for y, line := range lines {
					if ansi.StringWidth(line) != size[0] {
						t.Fatalf("row %d is %d cells wide: %q", y, ansi.StringWidth(line), line)
					}
				}
				if len(page.Hits) != 2 {
					t.Fatalf("overlay should publish only its two button hits: %+v", page.Hits)
				}
				for _, hit := range page.Hits {
					label := "[ Discard ]"
					if hit.ID == "keep" {
						label = "> [ Keep editing ]"
					}
					if text := ansi.Cut(lines[hit.Y], hit.X, hit.X+hit.W); !strings.Contains(text, label) {
						t.Errorf("hit %+v covers %q, want %q", hit, text, label)
					}
				}
				corner := chromeText("╭")
				width := min(size[0]-1, min(max(32, size[0]-8), 54))
				x := (size[0] - width) / 2
				top, bottom := -1, -1
				horizontal := strings.Repeat("─", width-2)
				topEdge, bottomEdge := chromeText("╭"+horizontal+"╮"), chromeText("╰"+horizontal+"╯")
				for y, line := range lines {
					if top == -1 && strings.Contains(line, topEdge) {
						top = y
						if at := ansi.Cut(line, x, x+1); x > 0 && at != corner {
							t.Errorf("box starts outside the centered column %d: %q", x, line)
						}
					}
					if y > top && strings.Contains(line, bottomEdge) {
						bottom = y
					}
				}
				if top <= 0 || bottom <= top || max(top, size[1]-1-bottom)-min(top, size[1]-1-bottom) > 1 {
					t.Errorf("box is not centered: top %d, bottom %d, height %d", top, bottom, size[1])
				}
				if mode.noColor {
					if frame != ansi.Strip(frame) {
						t.Fatal("NO_COLOR frame contains ANSI")
					}
				} else {
					dim := fg("muted").Background(lipgloss.Color(harborPalette["ink"]))
					if page.Lines[0] != paint(dim, ansi.Strip(page.Lines[0])) {
						t.Fatalf("underlying window controls did not dim: %q", page.Lines[0])
					}
					edge := fg("warn").Background(lipgloss.Color(harborPalette["button"]))
					if top >= 0 && !strings.Contains(page.Lines[top], paint(edge, topEdge)) {
						t.Fatal("modal surface color is missing")
					}
				}
			})
		}
	}
}
