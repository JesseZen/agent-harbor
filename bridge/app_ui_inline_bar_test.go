package main

import (
	"os"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestInlineChoiceBarRenderAndEdgeCases(t *testing.T) {
	// <= 1 choice is a no-op so single-variant models never show a redundant bar.
	if bar, detail := renderInlineChoiceBar(uiInlineChoiceBar{
		Label:   "Effort",
		Choices: []string{"High"},
		Detail:  "Single choice",
	}, 80); bar != "" || detail != "" {
		t.Fatalf("expected empty output for <=1 choice, got bar=%q detail=%q", bar, detail)
	}

	p := newUIPage(80, 20)
	p.inlineChoiceBar(uiInlineChoiceBar{Label: "Effort", Choices: []string{"OnlyOne"}})
	if len(p.Lines) != 0 || len(p.Hits) != 0 {
		t.Fatalf("expected page no-op for <=1 choice, got lines=%d hits=%d", len(p.Lines), len(p.Hits))
	}

	// Out-of-bounds SelectedIdx clamps safely to index 0; control sequences are stripped.
	bar, detail := renderInlineChoiceBar(uiInlineChoiceBar{
		Label:       "Reasoning\x1b]0;pwn\x07",
		Choices:     []string{"Inherited", "Medium\x1b[2J", "High"},
		SelectedIdx: -5,
		Detail:      "Uses profile default\x1b]0;bad\x07",
	}, 80)
	if strings.Contains(bar+detail, "\x1b]0;") || strings.Contains(bar+detail, "\x1b[2J") {
		t.Fatalf("control sequence leaked into output: bar=%q detail=%q", bar, detail)
	}
	plainBar := ansi.Strip(bar)
	if plainBar != "Reasoning  ◀ [Inherited] · Medium · High ▶" {
		t.Fatalf("unexpected plain bar: %q", plainBar)
	}
	if gotDetail := ansi.Strip(detail); gotDetail != "Uses profile default" {
		t.Fatalf("unexpected plain detail: %q", gotDetail)
	}

	// ShowDetail=false omits the secondary line on compact viewports.
	p = newUIPage(80, 20)
	p.inlineChoiceBar(uiInlineChoiceBar{
		Label:       "Effort",
		Choices:     []string{"Low", "Medium", "High"},
		SelectedIdx: 2,
		Detail:      "--effort high",
		ShowDetail:  uiBoolPtr(false),
	})
	if len(p.Lines) != 1 || !strings.Contains(ansi.Strip(p.Lines[0]), "[High]") {
		t.Fatalf("expected single bar line without detail, got lines=%q", p.Lines)
	}
}

func TestInlineChoiceBarWindowingAndNarrowRailGap(t *testing.T) {
	choices := []string{"Inherited", "Minimal", "Low", "Medium", "High", "Extra high", "Maximum"}
	for _, maxW := range []int{160, 100, 80, 56, 42, 30, 18, 8, 3} {
		bar, detail := renderInlineChoiceBar(uiInlineChoiceBar{
			Label:       "Reasoning",
			Choices:     choices,
			SelectedIdx: 4, // "High"
			Detail:      `-c model_reasoning_effort="high" · Greater reasoning depth for complex problems.`,
		}, maxW)
		if w := ansi.StringWidth(bar); w > maxW {
			t.Fatalf("maxW=%d: bar width %d > %d (%q)", maxW, w, maxW, ansi.Strip(bar))
		}
		if w := ansi.StringWidth(detail); w > maxW {
			t.Fatalf("maxW=%d: detail width %d > %d (%q)", maxW, w, maxW, ansi.Strip(detail))
		}
		if maxW >= 28 && !strings.Contains(ansi.Strip(bar), "[High]") {
			t.Fatalf("maxW=%d: windowed bar lost active selection [High]: %q", maxW, ansi.Strip(bar))
		}
	}

	// Verify narrow (<90 col) page with active viewport scroll rail preserves 1-cell gap before rail.
	p := newUIPage(46, 10)
	p.title("Inline bar rail test")
	p.PinnedTop = 1
	for i := 0; i < 12; i++ {
		p.inlineChoiceBar(uiInlineChoiceBar{
			Label:       "Reasoning",
			Choices:     choices,
			SelectedIdx: 4,
			Detail:      "Greater reasoning depth for complex problems and multi-step planning.",
		})
	}
	footer := newUIPage(46, 10)
	footer.shortcuts([]uiAction{{ID: "esc", Label: "Back", Key: "esc"}}, "")
	docked := p.withViewportFooter(footer, 10, 0)
	plain := ansi.Strip(docked.view())
	for idx, ln := range strings.Split(plain, "\n") {
		if idx == 0 || idx >= 8 {
			continue
		}
		runes := []rune(ln)
		last := runes[len(runes)-1]
		if (last == '█' || last == '│') && runes[len(runes)-2] != ' ' {
			t.Fatalf("narrow row %d touched scroll rail without 1-cell gap: %q", idx, ln)
		}
	}
}

func TestInlineChoiceBarNoColorAndASCII(t *testing.T) {
	prevProfile := lipgloss.Writer.Profile
	t.Cleanup(func() { lipgloss.Writer.Profile = prevProfile })

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("AGENT_HARBOR_ASCII", "")
		_ = os.Unsetenv("AGENT_HARBOR_ASCII")
		lipgloss.Writer.Profile = colorprofile.Ascii

		p := newUIPage(72, 8)
		p.inlineChoiceBar(uiInlineChoiceBar{
			Label:       "Effort",
			Choices:     []string{"Low", "Medium", "High"},
			SelectedIdx: 1,
			Detail:      "--effort medium · Balanced speed and reasoning depth.",
		})
		out := p.view()
		if strings.Contains(out, "\x1b[") {
			t.Fatalf("NO_COLOR=1 emitted ANSI escapes:\n%q", out)
		}
		if !strings.Contains(out, "Effort  ◀ Low · [Medium] · High ▶") {
			t.Fatalf("NO_COLOR=1 missing bracketed active choice:\n%s", out)
		}
	})

	t.Run("ascii", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("AGENT_HARBOR_ASCII", "1")
		lipgloss.Writer.Profile = colorprofile.Ascii

		for _, maxW := range []int{80, 38, 16} {
			bar, detail := renderInlineChoiceBar(uiInlineChoiceBar{
				Label:       "Variant · Tier",
				Choices:     []string{"Flash Lite", "Flash — Fast", "Carbon Medium", "Carbon High"},
				SelectedIdx: 2,
				Detail:      "--model gemini-4-carbon-medium · Balanced orchestrator tier.",
			}, maxW)
			combined := bar + "\n" + detail
			for _, uni := range []string{"◀", "▶", "·", "…", "—"} {
				if strings.Contains(combined, uni) {
					t.Fatalf("maxW=%d leaked Unicode glyph %q in ASCII mode:\n%s", maxW, uni, combined)
				}
			}
			if maxW == 80 && !strings.Contains(bar, "Variant . Tier  < Flash Lite / Flash - Fast / [Carbon Medium] / Carbon High >") {
				t.Fatalf("unexpected wide ASCII bar: %q", bar)
			}
		}
	})
}

func TestInlineChoiceBarMouseHits(t *testing.T) {
	p := newUIPage(80, 10)
	p.inlineChoiceBar(uiInlineChoiceBar{
		ID:          "effort",
		Label:       "Effort",
		Choices:     []string{"Low", "Medium", "High"},
		SelectedIdx: 1,
		Detail:      "Balanced speed and reasoning depth.",
	})

	wantIDs := []string{"effort:prev", "effort:seg:0", "effort:seg:1", "effort:seg:2", "effort:next"}
	if len(p.Hits) != len(wantIDs) {
		t.Fatalf("got hits=%+v, want %v", p.Hits, wantIDs)
	}
	for i, want := range wantIDs {
		h := p.Hits[i]
		if h.ID != want {
			t.Fatalf("hit[%d].ID = %q, want %q", i, h.ID, want)
		}
		if h.X < 1 || h.X+h.W > p.Width-1 || h.Y != 0 || h.H != 1 {
			t.Fatalf("hit %+v out of page bounds (width=%d)", h, p.Width)
		}
		if got := p.target(h.X, h.Y); got != want {
			t.Fatalf("p.target(%d, %d) = %q, want %q", h.X, h.Y, got, want)
		}
	}

	// Truncation ellipsis cells must never remain clickable hit targets.
	for _, maxW := range []int{1, 4, 8} {
		narrow := newUIPage(20, 6)
		narrow.inlineChoiceBar(uiInlineChoiceBar{
			ID:          "effort",
			Label:       "Reasoning",
			Choices:     []string{"Inherited", "High"},
			SelectedIdx: 1,
			Width:       maxW,
		})
		if got := narrow.target(maxW, 0); got != "" {
			t.Fatalf("maxW=%d: truncation ellipsis cell X=%d remained clickable (%q)", maxW, maxW, got)
		}
	}
}
