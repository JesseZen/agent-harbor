package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// uiProgressBar configures Harbor's shared Bubbles-backed progress bar.
// Minimal call pattern:
//
//	p.progressBar(uiProgressBar{Fraction: 0.6, Meta: "3/5", Role: "brand"})
type uiProgressBar struct {
	Label    string  // optional leading label
	Meta     string  // optional step summary (e.g. "3/5")
	Fraction float64 // progress ratio clamped to [0, 1]
	Role     string  // harborPalette role: "brand", "ok", "warn", "bad"
	Width    int     // optional max total width; 0 fits page content width
}

func (p *uiPage) progressBar(bar uiProgressBar) {
	lineW := max(1, p.Width-2)
	if p.Width < 90 && p.Width > 16 {
		lineW = p.Width - 3
	}
	p.line(renderProgressBar(bar, lineW))
}

func renderProgressBar(bar uiProgressBar, maxWidth int) string {
	maxWidth = max(1, maxWidth)
	if bar.Width > 0 && bar.Width < maxWidth {
		maxWidth = bar.Width
	}

	frac := bar.Fraction
	if math.IsNaN(frac) || frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}

	role := bar.Role
	if _, ok := harborPalette[role]; !ok {
		role = "brand"
	}

	ellipsis := "…"
	if asciiUI() {
		ellipsis = "."
	}

	pctText := fmt.Sprintf("%.0f%%", frac*100)
	metaText := cleanUI(strings.TrimSpace(bar.Meta))
	labelText := cleanUI(strings.TrimSpace(bar.Label))

	var prefixPlain, prefixStyled string
	if labelText != "" {
		prefixPlain = labelText + "  "
		prefixStyled = paint(fg("text"), labelText) + "  "
	}

	var suffixPlain, suffixStyled string
	if metaText != "" {
		suffixPlain = metaText + "  " + pctText
		suffixStyled = paint(fg("value"), metaText) + "  " + paint(fg(role).Bold(true), pctText)
	} else {
		suffixPlain = pctText
		suffixStyled = paint(fg(role).Bold(true), pctText)
	}

	const barGap = 2
	const defaultMaxBarWidth = 48
	prefixW := ansi.StringWidth(prefixPlain)
	suffixW := ansi.StringWidth(suffixPlain)
	availBar := maxWidth - prefixW - suffixW - barGap
	if availBar < 4 {
		fallback := strings.TrimSpace(prefixPlain + suffixPlain)
		return paint(fg(role), ansi.Truncate(fallback, maxWidth, ellipsis))
	}

	barW := availBar
	if bar.Width == 0 && barW > defaultMaxBarWidth {
		barW = defaultMaxBarWidth
	}

	fullChar, emptyChar := '▆', '─'
	if asciiUI() {
		fullChar, emptyChar = '#', '-'
	}
	profile := lipgloss.ColorProfile()
	if colorOff() {
		profile = termenv.Ascii
	}
	opts := []progress.Option{
		progress.WithWidth(barW),
		progress.WithFillCharacters(fullChar, emptyChar),
		progress.WithColorProfile(profile),
		progress.WithoutPercentage(),
	}
	if !colorOff() {
		opts = append(opts, progress.WithSolidFill(harborPalette[role]))
	}
	pm := progress.New(opts...)
	if !colorOff() {
		pm.EmptyColor = harborPalette["border"]
	}

	rendered := prefixStyled + pm.ViewAs(frac) + strings.Repeat(" ", barGap) + suffixStyled
	if ansi.StringWidth(rendered) > maxWidth {
		return ansi.Truncate(rendered, maxWidth, ellipsis)
	}
	return rendered
}

// clampScroll keeps a page scroll offset within [0, maxScroll] so repeated
// downward scroll inputs past the bottom never accumulate phantom offset.
func clampScroll(current, delta, maxScroll int) int {
	if maxScroll < 0 {
		maxScroll = 0
	}
	cur := max(0, min(current, maxScroll))
	return max(0, min(cur+delta, maxScroll))
}

// renderViewportLines slices scrollable body lines using Bubbles viewport so
// vertical clamping and windowing share one implementation.
func renderViewportLines(lines []string, width, height, offset int) ([]string, int, int) {
	if height <= 0 || len(lines) == 0 {
		return nil, 0, 0
	}
	vp := viewport.New(max(1, width), height)
	vp.SetContent(strings.Join(lines, "\n"))
	vp.SetYOffset(offset)
	maxScroll := max(0, vp.TotalLineCount()-height)
	visible := strings.Split(vp.View(), "\n")
	if len(visible) > height {
		visible = visible[:height]
	}
	return visible, vp.YOffset, maxScroll
}

// withViewportFooter renders a uiPage with a fixed shortcut footer, PinnedTop
// header rows, a Bubbles viewport-backed scrollable body, and a proportional
// right-edge scroll rail when content overflows.
func (p uiPage) withViewportFooter(footer uiPage, height, scroll int) uiPage {
	bar := footer.shortcutBar()
	if len(bar.Lines) >= height-1 {
		return p.dockFooter(bar, height, scroll)
	}
	available := max(1, height-len(bar.Lines))
	pinned := min(max(0, p.PinnedTop), min(len(p.Lines), max(0, available-1)))
	bodyLines := p.Lines[pinned:]
	bodyAvail := max(1, available-pinned)
	contentW := max(1, p.Width-2)

	visible, start, maxScroll := renderViewportLines(bodyLines, contentW, bodyAvail, scroll)

	out := newUIPage(p.Width, height)
	out.PinnedTop = pinned
	out.MaxScroll = maxScroll
	out.ListStart = p.ListStart
	out.Actions = append(append([]uiAction{}, p.Actions...), bar.Actions...)
	out.Lines = append(out.Lines, p.Lines[:pinned]...)
	out.Lines = append(out.Lines, visible...)
	for len(out.Lines) < available {
		out.line("")
	}
	for _, r := range p.Hits {
		if r.Y < pinned {
			if r.Y >= 0 && r.Y+r.H <= pinned {
				out.Hits = append(out.Hits, r)
			}
			continue
		}
		r.Y -= start
		if r.Y >= pinned && r.Y+r.H <= available {
			out.Hits = append(out.Hits, r)
		}
	}
	out.scrollRail(pinned, bodyAvail, len(bodyLines), start)
	offset := len(out.Lines)
	out.Lines = append(out.Lines, bar.Lines...)
	for _, r := range bar.Hits {
		r.Y += offset
		if r.Y+r.H <= height {
			out.Hits = append(out.Hits, r)
		}
	}
	return out
}
