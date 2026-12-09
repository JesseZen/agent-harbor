package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// uiInlineChoiceBar configures Harbor's shared inline segmented choice bar
// (used for model Effort, Reasoning, or Variant strips beneath a list/drawer).
// Minimal call pattern:
//
//	p.inlineChoiceBar(uiInlineChoiceBar{
//		Label:       "Effort",
//		Choices:     []string{"Low", "Medium", "High"},
//		SelectedIdx: 1,
//		Detail:      "--effort medium · Balanced speed and reasoning depth.",
//	})
type uiInlineChoiceBar struct {
	ID          string   // optional mouse hit prefix: registers "<ID>:prev", "<ID>:seg:<i>", "<ID>:next"
	Label       string   // optional leading label (e.g. "Effort", "Reasoning", "Variant")
	Choices     []string // ordered option labels; <= 1 renders nothing
	SelectedIdx int      // active option index; out-of-range clamps to 0
	Detail      string   // optional secondary description line
	ShowDetail  *bool    // nil defaults to true when Detail != ""; false hides Detail on short panes
	Width       int      // optional max width; 0 fits page content width
	Inactive    bool     // dims controls when rendered inside an unfocused workbench pane
}

func uiBoolPtr(v bool) *bool { return &v }

// inlineChoiceBar appends a shared inline choice bar (and optional detail line)
// to p, reserving a 1-cell right-edge scroll-rail gap on narrow (<90 col) pages.
func (p *uiPage) inlineChoiceBar(bar uiInlineChoiceBar) {
	if len(bar.Choices) <= 1 {
		return
	}
	if p.Inactive {
		bar.Inactive = true
	}
	lineW := max(1, p.Width-2)
	if p.Width < 90 && p.Width > 16 {
		lineW = p.Width - 3
	}
	barLine, detailLine, hits := layoutInlineChoiceBar(bar, lineW)
	if barLine == "" {
		return
	}
	y := len(p.Lines)
	p.line(barLine)
	for _, h := range hits {
		p.hit(h.ID, h.X, y+h.Y, h.W, h.H)
	}
	showDetail := bar.ShowDetail == nil || *bar.ShowDetail
	if showDetail && detailLine != "" {
		p.line(detailLine)
	}
}

// renderInlineChoiceBar formats the choice bar line and optional detail line
// within maxWidth without mutating a uiPage, allowing callers with custom
// line-budget checks to inspect both lines directly.
func renderInlineChoiceBar(bar uiInlineChoiceBar, maxWidth int) (string, string) {
	barLine, detailLine, _ := layoutInlineChoiceBar(bar, maxWidth)
	return barLine, detailLine
}

func layoutInlineChoiceBar(bar uiInlineChoiceBar, maxWidth int) (string, string, []uiRect) {
	if len(bar.Choices) <= 1 {
		return "", "", nil
	}
	maxWidth = max(1, maxWidth)
	if bar.Width > 0 && bar.Width < maxWidth {
		maxWidth = bar.Width
	}

	selectedIdx := bar.SelectedIdx
	if selectedIdx < 0 || selectedIdx >= len(bar.Choices) {
		selectedIdx = 0
	}

	var leftButton, rightButton string
	if bar.Inactive {
		leftButton, rightButton = renderStepperButtons(false, fg("border"))
	} else {
		leftButton, rightButton = renderStepperButtons(true, fg("brand"))
	}
	sep, windowEllipsis, truncEllipsis := " · ", "…", "…"
	if asciiUI() {
		sep, windowEllipsis, truncEllipsis = " / ", "...", "."
	}

	labelText := cleanUI(strings.TrimSpace(bar.Label))
	if asciiUI() {
		labelText = chromeText(labelText)
	}
	var prefixStyled string
	prefixLeadW := 0
	if labelText != "" {
		labelStyle := fg("label").Bold(true)
		if bar.Inactive {
			labelStyle = fg("muted")
		}
		prefixStyled = paint(labelStyle, labelText) + "  "
		prefixLeadW = ansi.StringWidth(labelText) + 2
	}

	cleanedChoices := make([]string, len(bar.Choices))
	for i, ch := range bar.Choices {
		c := cleanUI(ch)
		if asciiUI() {
			c = chromeText(c)
		}
		cleanedChoices[i] = c
	}

	renderPart := func(i int) (plain, styled string) {
		label := cleanedChoices[i]
		if i == selectedIdx {
			plain = "[" + label + "]"
			selStyle := fg("brand").Bold(true)
			if bar.Inactive {
				selStyle = fg("section")
			}
			return plain, paint(selStyle, plain)
		}
		return label, paint(fg("muted"), label)
	}

	buildBar := func(lo, hi int) (string, []uiRect) {
		parts := make([]string, 0, hi-lo+3)
		var hits []uiRect
		x := 1 + prefixLeadW
		leftW := ansi.StringWidth(leftButton)
		if bar.ID != "" {
			hits = append(hits, uiRect{X: x, Y: 0, W: leftW - 1, H: 1, ID: bar.ID + ":prev"})
		}
		x += leftW
		sepW := ansi.StringWidth(sep)

		appendToken := func(plain, styled, hitID string) {
			if len(parts) > 0 {
				x += sepW
			}
			w := ansi.StringWidth(plain)
			if hitID != "" && w > 0 {
				hits = append(hits, uiRect{X: x, Y: 0, W: w, H: 1, ID: hitID})
			}
			parts = append(parts, styled)
			x += w
		}

		if lo > 0 {
			appendToken(windowEllipsis, paint(fg("muted"), windowEllipsis), "")
		}
		for i := lo; i <= hi; i++ {
			plain, styled := renderPart(i)
			hitID := ""
			if bar.ID != "" {
				hitID = fmt.Sprintf("%s:seg:%d", bar.ID, i)
			}
			appendToken(plain, styled, hitID)
		}
		if hi < len(cleanedChoices)-1 {
			appendToken(windowEllipsis, paint(fg("muted"), windowEllipsis), "")
		}

		x++ // space before rightArrow
		rightW := ansi.StringWidth(rightButton) - 1
		if bar.ID != "" {
			hits = append(hits, uiRect{X: x, Y: 0, W: rightW, H: 1, ID: bar.ID + ":next"})
		}
		joined := prefixStyled + leftButton + strings.Join(parts, paint(fg("muted"), sep)) + rightButton
		return joined, hits
	}

	lo, hi := 0, len(cleanedChoices)-1
	barLine, hits := buildBar(lo, hi)
	if ansi.StringWidth(barLine) > maxWidth {
		lo, hi = selectedIdx, selectedIdx
		for lo > 0 || hi < len(cleanedChoices)-1 {
			progressed := false
			if lo > 0 {
				if cand, _ := buildBar(lo-1, hi); ansi.StringWidth(cand) <= maxWidth {
					lo--
					progressed = true
				}
			}
			if hi < len(cleanedChoices)-1 {
				if cand, _ := buildBar(lo, hi+1); ansi.StringWidth(cand) <= maxWidth {
					hi++
					progressed = true
				}
			}
			if !progressed {
				break
			}
		}
		barLine, hits = buildBar(lo, hi)
	}

	if ansi.StringWidth(barLine) > maxWidth {
		barLine = ansi.Truncate(barLine, maxWidth, truncEllipsis)
		safeLimitX := 1 + max(0, maxWidth-ansi.StringWidth(truncEllipsis))
		clipped := hits[:0]
		for _, h := range hits {
			if h.X >= 1 && h.X+h.W <= safeLimitX {
				clipped = append(clipped, h)
			}
		}
		hits = clipped
	}

	detailText := cleanUI(strings.TrimSpace(bar.Detail))
	detailLine := ""
	if detailText != "" {
		if asciiUI() {
			detailText = chromeText(detailText)
		}
		detailLine = paint(fg("muted"), ansi.Truncate(detailText, maxWidth, truncEllipsis))
	}
	return barLine, detailLine, hits
}
