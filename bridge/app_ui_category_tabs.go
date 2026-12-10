package main

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Secondary tabs are text segments, not padded boxes. Gaps and the optional
// hint are inert; hit regions cover exactly the visible numbered labels.
type uiCategoryTab struct {
	id, label       string
	active, hovered bool
}

func (tab uiCategoryTab) text() string {
	if tab.active {
		return "[" + tab.label + "]"
	}
	return tab.label
}

func categoryTabsWidth(tabs []uiCategoryTab, gap string) int {
	width := max(0, len(tabs)-1) * ansi.StringWidth(gap)
	for _, tab := range tabs {
		width += ansi.StringWidth(tab.text())
	}
	return width
}

func (p *uiPage) categoryTabs(tabs []uiCategoryTab, gap, hint string) {
	y, available, used := len(p.Lines), max(1, p.Width-2), 0
	var b strings.Builder
	for i, tab := range tabs {
		if i > 0 {
			b.WriteString(gap)
			used += ansi.StringWidth(gap)
		}
		label := tab.text()
		style := fg("muted")
		if tab.active {
			style = fg("brand").Bold(true)
		} else if tab.hovered {
			style = fg("text").Underline(true)
		}
		b.WriteString(paint(style, label))
		width := ansi.StringWidth(label)
		p.hit(tab.id, 1+used, y, min(width, available-used), 1)
		used += width
	}
	if hint != "" && used+2+ansi.StringWidth(hint) <= available {
		b.WriteString(strings.Repeat(" ", available-used-ansi.StringWidth(hint)))
		b.WriteString(paint(fg("muted"), hint))
	}
	p.line(b.String())
}
