package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func sessionsSearchFixture(t testing.TB) harborModel {
	t.Helper()
	t.Setenv("AGENT_HARBOR_REDUCED_MOTION", "1")
	m := newHarborModel(&fakeApplicationService{})
	t.Cleanup(m.cancelRefresh)
	m.width, m.height, m.refreshing = 100, 30, false
	m.contentSnapshot = &sessionContentSnapshot{Entries: make(map[string]sessionContentEntry)}
	const paragraph = "Synthetic transcript with repeated common words, Straße, 中文 and code examples. "
	const bodyEnd = "late-match"
	const bodyBytes = 64 << 10
	prefix := "Needle " + strings.Repeat(paragraph, (bodyBytes-len("Needle ")-len(bodyEnd))/len(paragraph))
	text := prefix + strings.Repeat("x", bodyBytes-len(prefix)-len(bodyEnd)) + bodyEnd
	folded := normalizeSessionSearchText(text)
	for i := range 133 {
		id := fmt.Sprintf("fixture-%03d", i)
		m.sessions = append(m.sessions, sessionView{
			session: session{ID: id, Name: fmt.Sprintf("Worker %03d", i), WorkingDirectory: "/synthetic/project"},
			Runtime: runtimeObservation{Presence: "not_started"},
		})
		m.contentSnapshot.Entries[id] = sessionContentEntry{Text: strings.Clone(folded), display: strings.Clone(text)}
	}
	next, _ := m.Update(uiKey("/"))
	return next.(harborModel)
}

func sessionSearchFrame(m harborModel, msg tea.Msg) harborModel {
	next, _ := m.Update(msg)
	m = next.(harborModel)
	_ = m.View()
	return m
}

func sessionSearchTraffic(m harborModel) harborModel {
	m = sessionSearchFrame(m, uiKey("needle"))
	wheel := tea.MouseWheelMsg(tea.Mouse{X: 30, Y: 14, Button: tea.MouseWheelDown})
	for i := range 200 {
		switch i % 4 {
		case 0:
			m = sessionSearchFrame(m, uiKey(strings.Repeat("[<65;32;20M", 23)+fmt.Sprint(i)))
		case 1:
			m = sessionSearchFrame(m, wheelBurstMsg{mouse: wheel, steps: 8})
		case 2:
			m = sessionSearchFrame(m, uiKey("backspace"))
		case 3:
			m = sessionSearchFrame(m, wheel)
		}
	}
	return m
}

func sessionSearchResultTraffic(m harborModel) harborModel {
	m = sessionSearchFrame(m, uiKey("needl"))
	wheel := tea.MouseWheelMsg(tea.Mouse{X: 10, Y: 14, Button: tea.MouseWheelDown})
	for i := range 200 {
		switch i % 4 {
		case 0:
			m = sessionSearchFrame(m, uiKey("e"))
		case 1:
			m = sessionSearchFrame(m, wheelBurstMsg{mouse: wheel, steps: 8})
		case 2:
			m = sessionSearchFrame(m, uiKey("backspace"))
		case 3:
			m = sessionSearchFrame(m, wheel)
		}
	}
	return m
}

func TestSessionsContentSearchTraffic(t *testing.T) {
	m := sessionsSearchFixture(t)
	start := time.Now()
	m = sessionSearchTraffic(m)
	elapsed := time.Since(start)
	t.Logf("200 search and wheel frames on 133 × 64 KiB: %s", elapsed)
	if elapsed >= time.Second {
		t.Fatalf("search and wheel exceeded 1 s: %s", elapsed)
	}
	if len(m.filter) != sessionSearchCharLimit-1 || m.input.Value() != m.filter || m.input.CharLimit != 1024 {
		t.Fatalf("Sessions query limit leaked or did not apply: length=%d shared limit=%d", len(m.filter), m.input.CharLimit)
	}

	m = sessionsSearchFixture(t)
	start = time.Now()
	m = sessionSearchResultTraffic(m)
	elapsed = time.Since(start)
	t.Logf("200 frames scrolling and editing a 133-result content search: %s", elapsed)
	if elapsed >= time.Second || m.filter != "needl" || m.mouseListStart == 0 {
		t.Fatalf("content search or scrolling stalled: elapsed=%s query=%q scroll=%d", elapsed, m.filter, m.mouseListStart)
	}
}

func TestSessionsContentSearchNarrowWheel(t *testing.T) {
	m := sessionsSearchFixture(t)
	m.width = 80
	m = sessionSearchFrame(m, uiKey("late-match"))
	g := m.sessionGeometry()
	if g.split {
		t.Fatal("fixture must use the single-column layout")
	}
	snippet := func(m harborModel) string {
		return ansi.Strip(m.sessionsLayout().Lines[g.top+g.body])
	}
	want := snippet(m)
	if !strings.Contains(want, "late-match") {
		t.Fatalf("bottom notice is missing the late content hit: %q", want)
	}
	key := sessionsContentNoticeKey{
		id: m.sessions[0].ID, query: m.filter, snapshot: m.contentSnapshot,
		width: m.width - 2, colorOff: colorOff(), asciiUI: asciiUI(),
	}
	cached, ok := m.hitCache.lookupSessionsContentNotice(key)
	if !ok || !strings.Contains(ansi.Strip(cached), "late-match") {
		t.Fatal("render did not cache the selected content notice")
	}
	wheel := tea.MouseWheelMsg(tea.Mouse{X: 10, Y: g.top + 1, Button: tea.MouseWheelDown})
	start := time.Now()
	for i := range 200 {
		var msg tea.Msg = wheel
		if i%2 == 0 {
			msg = wheelBurstMsg{mouse: wheel, steps: 8}
		}
		next, _ := m.Update(msg)
		m = next.(harborModel)
		if line, ok := m.hitCache.lookupSessionsContentNotice(key); !ok || line != cached {
			t.Fatalf("wheel frame %d invalidated the cached notice", i)
		}
		_ = m.View()
	}
	t.Logf("200 narrow wheel frames, 133 × 64 KiB, match at end: %s", time.Since(start))
	if got := snippet(m); got != want || m.mouseListStart == 0 || m.filter != "late-match" {
		t.Fatalf("wheel changed the query or snippet, or failed to scroll: query=%q scroll=%d snippet=%q", m.filter, m.mouseListStart, got)
	}
}

func TestSessionsContentSearchWheelHover(t *testing.T) {
	m := sessionSearchFrame(sessionsSearchFixture(t), uiKey("needle"))
	g := m.sessionGeometry()
	x, y := 10, g.top+2
	m = sessionSearchFrame(m, tea.MouseMotionMsg(tea.Mouse{X: x, Y: y}))
	before := m.rowHover
	m = sessionSearchFrame(m, tea.MouseWheelMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseWheelDown}))
	want := m.cachedHitTarget(x, y)
	if before == "" || want == "" || want == before || m.rowHover != want {
		t.Fatalf("hover before=%q after=%q hit=%q", before, m.rowHover, want)
	}
	up := tea.MouseWheelMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseWheelUp})
	m = sessionSearchFrame(m, wheelBurstMsg{mouse: up, steps: -1000})
	if m.mouseListStart != 0 || m.rowHover == "" {
		t.Fatalf("fixture failed to return to the top with hover: scroll=%d hover=%q", m.mouseListStart, m.rowHover)
	}
	const cached = "CLAMPED-WHEEL-VIEW"
	m.hitCache.storeView(m.screen, m.width, m.height, m.rowHover, m.uiHover, cached)
	next, _ := m.Update(up)
	if got := next.View().Content; got != cached {
		t.Fatal("clamped wheel rebuilt the frame")
	}

}

func TestSessionsContentSearchMixedMouseFrames(t *testing.T) {
	const frames = 200
	m := sessionSearchFrame(sessionsSearchFixture(t), uiKey("needle"))
	g := m.sessionGeometry()
	_, total, _ := m.sessionListPlan(g)
	maxScroll := total - g.body
	sgr := func(button, x, y int) string {
		return fmt.Sprintf("\x1b[<%d;%d;%dM", button, x+1, y+1)
	}
	chunks := make([]string, 0, frames+1)
	stepsFor := func(frame int) int {
		if frame >= 70 && frame < 140 {
			return -3
		}
		return 3
	}
	for frame := range frames {
		button := 65
		if stepsFor(frame) < 0 {
			button = 64
		}
		wheel := sgr(button, 10, g.top+3)
		chunks = append(chunks, sgr(35, 15, g.top+4)+wheel+sgr(35, 15, g.top+5)+wheel+wheel+
			sgr(35, 15, g.top+2+frame%5))
	}
	chunks = append(chunks, "\x03")
	input := &mouseInputFramer{
		source: &mouseInputChunks{chunks: chunks},
		ready:  func(time.Time) bool { return true },
	}
	clock := time.Unix(1, 0)
	c := newMouseCoalescer()
	defer c.Close()
	c.now = func() time.Time { return clock }
	c.page, c.lastFrame = mousePageOf(m), clock
	frame, scroll, raw, clamped := 0, 0, 0, 0
	capture := &mouseInputTestModel{harbor: m}
	capture.after = func(msg tea.Msg, updated harborModel) {
		wheel, ok := msg.(wheelBurstMsg)
		if !ok {
			if _, motion := msg.(tea.MouseMotionMsg); motion {
				return
			}
			if _, mouse := msg.(tea.MouseMsg); !mouse {
				return
			}
			t.Errorf("non-wheel message escaped mouse traffic: %#v", msg)
			return
		}
		latestY := g.top + 2 + frame%5
		steps := stepsFor(frame)
		nextScroll := clampScroll(scroll, steps*g.row, maxScroll)
		if nextScroll == scroll {
			clamped++
		}
		scroll = nextScroll
		_ = updated.View()
		id := updated.cachedHitTarget(15, latestY)
		if wheel.steps != steps || updated.mouseListStart != scroll || wheel.pointer == nil || wheel.pointer.X != 15 || wheel.pointer.Y != latestY {
			t.Errorf("frame %d: steps=%d/%d scroll=%d/%d pointer=%#v", frame, wheel.steps, steps, updated.mouseListStart, scroll, wheel.pointer)
		}
		if id == "" || updated.rowHover != id || updated.filter != "needle" || updated.input.Value() != "needle" || updated.searchFocus != "sessions" {
			t.Errorf("frame %d: hover=%q hit=%q query=%q value=%q focus=%q", frame, updated.rowHover, id, updated.filter, updated.input.Value(), updated.searchFocus)
		}
		frame++
	}
	filter := func(model tea.Model, msg tea.Msg) tea.Msg {
		if _, ok := msg.(tea.MouseMsg); ok {
			raw++
			if raw%6 == 0 {
				// Feed every burst through the first eligible event in the
				// next frame without making the test sleep for 200 intervals.
				clock = clock.Add(mouseFrameInterval)
			}
		}
		return c.Filter(model.(*mouseInputTestModel).harbor, msg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	program := tea.NewProgram(capture, tea.WithContext(ctx), tea.WithInput(input), tea.WithFilter(filter),
		tea.WithOutput(io.Discard), tea.WithWindowSize(m.width, m.height), tea.WithoutRenderer(), tea.WithoutSignalHandler())
	start := time.Now()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	t.Logf("%d mixed frames, %d raw mouse events, %d clamped frames in %s", frame, raw, clamped, elapsed)
	if frame != frames || raw != frames*6 || clamped == 0 || elapsed >= time.Second {
		t.Fatalf("mixed mouse traffic: raw=%d rendered=%d clamped=%d elapsed=%s", raw, frame, clamped, elapsed)
	}
}

func BenchmarkSessionsContentSearch(b *testing.B) {
	longQuery := "needle" + strings.Repeat("[<65;32;20M", 23)[:250]
	for _, spec := range []struct {
		name  string
		query string
	}{
		{"one-key", "n"},
		{"content-hit", "needle"},
		{"late-content-hit", "late-match"},
		{"256-rune-miss", longQuery},
	} {
		b.Run(spec.name, func(b *testing.B) {
			m := sessionsSearchFixture(b)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				sessionSearchFrame(m, uiKey(spec.query))
				// Measure ranking a new query, including when the same key is
				// repeated by the benchmark.
				m.sessionSearchCache.recent = [2]sessionSearchCacheEntry{}
			}
		})
	}
	b.Run("rank-256-rune-miss", func(b *testing.B) {
		m := sessionsSearchFixture(b)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			rankSessionSearch(m.sessions, longQuery, m.contentSnapshot.Entries)
		}
	})
	b.Run("200-frames", func(b *testing.B) {
		m := sessionsSearchFixture(b)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			sessionSearchTraffic(m)
		}
	})
	b.Run("200-frames-with-results", func(b *testing.B) {
		m := sessionsSearchFixture(b)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			sessionSearchResultTraffic(m)
		}
	})
}
