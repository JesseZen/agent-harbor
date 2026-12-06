package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/unix"
)

type mouseInputChunks struct {
	chunks []string
}

func (r *mouseInputChunks) Read(p []byte) (int, error) {
	if len(r.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.chunks[0])
	r.chunks[0] = r.chunks[0][n:]
	if r.chunks[0] == "" {
		r.chunks = r.chunks[1:]
	}
	return n, nil
}

type mouseInputTestModel struct {
	harbor  harborModel
	wheels  int
	escapes int
	started chan struct{}
	events  chan string
	after   func(tea.Msg, harborModel)
}

func (m *mouseInputTestModel) Init() tea.Cmd {
	if m.started != nil {
		close(m.started)
	}
	return nil
}
func (*mouseInputTestModel) View() tea.View {
	view := tea.NewView("")
	view.MouseMode = tea.MouseModeAllMotion
	return view
}

func (m *mouseInputTestModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var event string
	switch v := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case v.Code == 'c' && v.Mod.Contains(tea.ModCtrl):
			return m, tea.Quit
		case v.Code == tea.KeyEsc:
			if !v.Mod.Contains(tea.ModAlt) {
				m.escapes++
				event = "esc"
			}
		}
	case tea.MouseMsg:
		mouse := v.Mouse()
		if _, wheel := v.(tea.MouseWheelMsg); wheel && mouse.X == 31 && mouse.Y == 19 {
			m.wheels++
			event = "wheel"
		}
	}
	next, _ := m.harbor.Update(msg)
	m.harbor = next.(harborModel)
	if m.after != nil {
		m.after(msg, m.harbor)
	}
	if m.events != nil && event != "" {
		m.events <- event
	}
	return m, nil
}

func TestMouseInputFraming(t *testing.T) {
	const down, up, x10 = "\x1b[<65;32;20M", "\x1b[<64;32;20M", "\x1b[Ma@4"
	for _, c := range []struct {
		name    string
		chunks  []string
		wheels  int
		escapes int
		query   string
	}{
		{"split after ESC", []string{down[:1], down[1:]}, 1, 0, "needle"},
		{"split inside parameters", []string{down[:2], down[2:8], down[8:]}, 1, 0, "needle"},
		{"X10 payload", []string{x10[:3], x10[3:4], x10[4:]}, 1, 0, "needle"},
		{"200 frames crossing 256 bytes", []string{strings.Repeat(down+up, 100)}, 200, 0, "needle"},
		{"literal keys", []string{"[", "<", "1", ";", "2", ";", "3", "M"}, 0, 0, "needle[<1;2;3M"},
		{"bracketed paste", []string{pasteStart[:4], pasteStart[4:] + "[<1;", "2;3M中文" + pasteEnd}, 0, 0, "needle[<1;2;3M中文"},
		{"Alt bracket after CSI timeout", []string{"\x1b["}, 0, 0, "needle"},
		{"identical bare text", []string{down[1:]}, 0, 0, "needle" + down[1:]},
		{"keyboard mixed with mouse", []string{"A" + down[:1], down[1:] + "B"}, 1, 0, "needleAB"},
		{"standalone ESC", []string{"\x1b"}, 0, 1, ""},
		{"ESC then SGR in one read", []string{"\x1b" + down}, 1, 1, ""},
		{"ESC then X10 in one read", []string{"\x1b" + x10}, 1, 1, ""},
		{"ESC then partial SGR", []string{"\x1b" + down[:5], down[5:]}, 1, 1, ""},
		{"ESC then paste in one read", []string{"\x1b" + pasteStart + "[<1;2;3M" + pasteEnd}, 0, 1, "[<1;2;3M"},
		{"ESC then split paste opener", []string{"\x1b" + pasteStart[:3], pasteStart[3:] + "[<1;2;3M" + pasteEnd}, 0, 1, "[<1;2;3M"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newHarborModel(&fakeApplicationService{})
			t.Cleanup(m.cancelRefresh)
			m.searchFocus = "sessions"
			m.input.Focus()
			m.input.SetValue("needle")
			m.filter = "needle"
			capture := &mouseInputTestModel{harbor: m}
			source := &mouseInputChunks{chunks: append(c.chunks, "\x03")}
			input := &mouseInputFramer{source: source, ready: func(deadline time.Time) bool {
				// The test supplies Ctrl-C after the lone Esc timeout.
				if len(source.chunks) > 1 {
					return true
				}
				time.Sleep(max(0, time.Until(deadline)))
				return false
			}}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			program := tea.NewProgram(capture, tea.WithContext(ctx), tea.WithInput(input),
				tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithoutSignalHandler())
			if _, err := program.Run(); err != nil {
				t.Fatal(err)
			}
			if capture.wheels != c.wheels || capture.escapes != c.escapes ||
				capture.harbor.filter != c.query || capture.harbor.input.Value() != c.query ||
				capture.harbor.searchFocus != "sessions" {
				t.Fatalf("wheels=%d escapes=%d query=%q input=%q focus=%q",
					capture.wheels, capture.escapes, capture.harbor.filter, capture.harbor.input.Value(), capture.harbor.searchFocus)
			}
		})
	}
}

func TestMouseInputPollRetriesEINTR(t *testing.T) {
	const frame = "\x1b[<65;32;20M"
	source := &mouseInputChunks{chunks: []string{frame[:1], frame[1:]}}
	var timeouts []int
	input := &mouseInputFramer{source: source, ready: func(deadline time.Time) bool {
		return mouseInputReady(0, deadline, func(_ []unix.PollFd, ms int) (int, error) {
			timeouts = append(timeouts, ms)
			if len(timeouts) == 1 {
				time.Sleep(5 * time.Millisecond)
				return -1, unix.EINTR
			}
			return 1, nil
		})
	}}
	var buf [256]byte
	n, err := input.Read(buf[:])
	if n != 0 || err != nil {
		t.Fatalf("partial read = %q, %v; want an empty read", buf[:n], err)
	}
	n, err = input.Read(buf[:])
	if err != nil || string(buf[:n]) != frame {
		t.Fatalf("interrupted poll split the frame: %q, %v", buf[:n], err)
	}
	if len(timeouts) != 2 || timeouts[0] != 50 || timeouts[1] <= 0 || timeouts[1] >= timeouts[0] {
		t.Fatalf("poll did not retry with the remaining timeout: %v", timeouts)
	}
}

type mouseInputReadFunc func([]byte) (int, error)

func (f mouseInputReadFunc) Read(p []byte) (int, error) { return f(p) }

func TestMouseInputPTY(t *testing.T) {
	const sgr, x10 = "\x1b[<65;32;20M", "\x1b[Ma@4"
	for _, tc := range []struct {
		name, first, second string
		delay               time.Duration
		events              []string
		query               string
	}{
		{"35 ms after ESC", sgr[:1], sgr[1:], 35 * time.Millisecond, []string{"wheel"}, "needle"},
		{"80 ms after ESC", sgr[:1], sgr[1:], 80 * time.Millisecond, []string{"esc", "wheel"}, ""},
		{"150 ms after CSI", sgr[:2], sgr[2:], 150 * time.Millisecond, []string{"wheel"}, "needle"},
		{"350 ms after CSI", sgr[:2], sgr[2:], 350 * time.Millisecond, []string{"wheel"}, "needle"},
		{"350 ms after ESC", sgr[:1], sgr[1:], 350 * time.Millisecond, []string{"esc", "wheel"}, ""},
		{"ESC with buffered SGR", "\x1b" + sgr, "", 0, []string{"esc", "wheel"}, ""},
		{"ESC with buffered X10", "\x1b" + x10, "", 0, []string{"esc", "wheel"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			master, slave, err := openPTYPair()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = master.Close()
				_ = slave.Close()
			})
			state, err := term.MakeRaw(slave.Fd())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := term.Restore(slave.Fd(), state); err != nil {
					t.Errorf("restore PTY: %v", err)
				}
			})
			input := newTerminalMouseInput(slave)
			defer input.stop()
			firstRead := make(chan struct{})
			if tc.second != "" {
				input.framer.source = mouseInputReadFunc(func(p []byte) (int, error) {
					n, err := slave.Read(p)
					if n == len(tc.first) && string(p[:n]) == tc.first {
						close(firstRead)
					}
					return n, err
				})
			}
			m := newHarborModel(&fakeApplicationService{})
			t.Cleanup(m.cancelRefresh)
			m.searchFocus, m.filter = "sessions", "needle"
			m.input.Focus()
			m.input.SetValue(m.filter)
			capture := &mouseInputTestModel{harbor: m, started: make(chan struct{}), events: make(chan string, 8)}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			done := make(chan error, 1)
			program := tea.NewProgram(capture, tea.WithContext(ctx), tea.WithInput(input),
				tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
			go func() {
				_, err := program.Run()
				done <- err
			}()
			finished := false
			defer func() {
				cancel()
				if !finished {
					<-done
				}
			}()
			select {
			case <-capture.started:
			case <-ctx.Done():
				t.Fatal("PTY program did not start")
			}
			if _, err := master.WriteString(tc.first); err != nil {
				t.Fatal(err)
			}
			if tc.second != "" {
				select {
				case <-firstRead:
				case <-ctx.Done():
					t.Fatal("isolated ESC did not reach the PTY reader")
				}
				start := time.Now()
				time.Sleep(tc.delay)
				if _, err := master.WriteString(tc.second); err != nil {
					t.Fatal(err)
				}
				t.Logf("wrote SGR continuation %s after ESC read", time.Since(start))
			}
			// Wait for the mouse before sending anything else to the program.
			for _, want := range tc.events {
				select {
				case got := <-capture.events:
					if got != want {
						t.Fatalf("PTY event = %s, want %s", got, want)
					}
				case <-time.After(time.Second):
					program.Quit()
					<-done
					finished = true
					t.Fatalf("PTY event %s was not delivered: query=%q", want, capture.harbor.filter)
				}
			}
			program.Quit()
			err = <-done
			finished = true
			if err != nil {
				t.Fatal(err)
			}
			if capture.harbor.filter != tc.query || capture.harbor.input.Value() != tc.query ||
				capture.harbor.searchFocus != "sessions" {
				t.Fatalf("PTY wheel changed input: query=%q value=%q focus=%q",
					capture.harbor.filter, capture.harbor.input.Value(), capture.harbor.searchFocus)
			}
		})
	}
}

func TestMouseInputPreservesTerminalForSubprocesses(t *testing.T) {
	input := newTerminalMouseInput(os.Stdin)
	editor := terminalProcess{&exec.Cmd{}}
	editor.SetStdin(input)
	login := &accountLoginExec{}
	login.SetStdin(input)
	switcher := &agySwitchExec{}
	switcher.SetStdin(input)
	if editor.Stdin != os.Stdin || login.input != os.Stdin || switcher.input != os.Stdin {
		t.Fatal("terminal command did not receive the underlying file")
	}
}

func TestMouseInputCompleteUnitsAtEverySplit(t *testing.T) {
	for _, tc := range []struct{ name, unit string }{
		{"UTF-8", "🧭"},
		{"SGR press", "\x1b[<65;32;20M"},
		{"SGR release", "\x1b[<0;1;20m"},
		{"X10", "\x1b[Ma@4"},
		{"CSI", "\x1b[1;3D"},
		{"SS3", "\x1bOP"},
		{"Alt SS3", "\x1b\x1bOP"},
		{"paste", pasteStart + "[<1;2;3M\x1b[<65;32;20M中文" + pasteEnd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, offset := range []int{0, 255, 256, 257} {
				for split := 1; split <= len(tc.unit); split++ {
					prefix := strings.Repeat("a", offset)
					chunks := []string{prefix + tc.unit[:split], tc.unit[split:] + "z"}
					source := &mouseInputChunks{chunks: chunks}
					input := &mouseInputFramer{source: source, ready: func(time.Time) bool { return true }}
					var got strings.Builder
					var buf [256]byte
					for {
						n, err := input.Read(buf[:])
						if err == io.EOF {
							break
						}
						if err != nil {
							t.Fatalf("offset %d split %d: %d bytes, %v", offset, split, n, err)
						}
						got.Write(buf[:n])
						end := got.Len()
						if end > offset && end < offset+len(tc.unit) {
							t.Fatalf("offset %d split %d: leaked partial %q", offset, split, got.String()[offset:])
						}
					}
					if want := prefix + tc.unit + "z"; got.String() != want {
						t.Fatalf("offset %d split %d: got %q, want %q", offset, split, got.String(), want)
					}
				}
			}
		})
	}
}

func TestMouseInputImmediatelyDeliversCompletePrefix(t *testing.T) {
	const wheel = "\x1b[<65;32;20M"
	for _, tail := range []string{"\x1b", "\x1b[", "\x1b[<65;", "\x1b[Ma", "\x1b[1;", "中"[:1], pasteStart} {
		source := &mouseInputChunks{chunks: []string{wheel + tail}}
		polls := 0
		input := &mouseInputFramer{source: source, ready: func(time.Time) bool {
			polls++
			return true
		}}
		p := make([]byte, 256)
		n, err := input.Read(p)
		if string(p[:n]) != wheel || err != nil || polls != 0 {
			t.Fatalf("tail %q: first read got %q, err=%v, polls=%d", tail, p[:n], err, polls)
		}
		if n, err = input.Read(p); n != 0 || err != io.EOF {
			t.Fatalf("tail %q leaked at EOF: got %q, err=%v", tail, p[:n], err)
		}
	}
}

func TestMouseInputBadFramesAndReadErrors(t *testing.T) {
	const wheel = "\x1b[<65;32;20M"
	brokenRead := io.ErrUnexpectedEOF
	for _, readErr := range []error{io.EOF, brokenRead} {
		t.Run(readErr.Error(), func(t *testing.T) {
			chunks := []string{
				"ok\x1b[<-65;32", ";20M\x1b[<65;bad",
				"data\x1b[Ma" + wheel + "\x1b[<-1",
				";0;2M" + wheel + "\x1b[<65;32;",
			}
			source := mouseInputReadFunc(func(p []byte) (int, error) {
				if len(chunks) == 0 {
					t.Fatal("read after source reported an error")
				}
				n := copy(p, chunks[0])
				chunks = chunks[1:]
				if len(chunks) == 0 {
					return n, readErr
				}
				return n, nil
			})
			input := &mouseInputFramer{source: source, ready: func(time.Time) bool { return true }}
			got, err := io.ReadAll(input)
			wantErr := readErr
			if readErr == io.EOF {
				wantErr = nil
			}
			if want := "ok-65;32;20Mbaddata" + wheel + "-1;0;2M" + wheel; string(got) != want || err != wantErr {
				t.Fatalf("resynced input = %q, err=%v; want %q, %v", got, err, want, wantErr)
			}
		})
	}
}

func TestMouseInputExpiredCSIWithWheelTail(t *testing.T) {
	const wheel = "\x1b[<65;32;20M"
	input := &mouseInputFramer{
		buf:    []byte(wheel[:2]),
		since:  time.Now().Add(-mouseInputCSIWait),
		ready:  func(time.Time) bool { return false },
		source: &mouseInputChunks{chunks: []string{wheel[2:]}},
	}
	got, err := io.ReadAll(input)
	if want := "\x1b[91;3u" + wheel; string(got) != want || err != nil {
		t.Fatalf("expired CSI and repaired wheel = %q, %v; want %q", got, err, want)
	}
}

func TestMouseInputTimeoutRepairsOnlyNextTail(t *testing.T) {
	const prefix = "\x1b"
	const text = "[<1;2;3M"
	for _, tc := range []struct {
		name   string
		chunks []string
		want   string
	}{
		{"intact optional bracket", []string{text + "suffix"}, "\x1b" + text + "suffix"},
		{"intact without bracket", []string{text[1:]}, "\x1b" + text},
		{"split SGR tail", []string{"[<65;", "32;20M"}, "\x1b[<65;32;20M"},
		{"split at left bracket and angle", []string{"[<", "65;32;20M"}, "\x1b[<65;32;20M"},
		{"malformed tail stays literal", []string{"[<65;abc"}, "[<65;abc"},
		{"literal keys after timeout", strings.Split(text, ""), text},
		{"unrelated key cancels repair", []string{"a", text}, "a" + text},
		{"bracketed paste after timeout", []string{pasteStart, text, pasteEnd}, pasteStart + text + pasteEnd},
		{"expired window", []string{text}, text},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &mouseInputChunks{chunks: []string{prefix}}
			input := &mouseInputFramer{source: source, ready: func(deadline time.Time) bool {
				// The prefix is already older than its deadline.
				return time.Now().Before(deadline)
			}, since: time.Now().Add(-time.Second)}
			var buf [256]byte
			n, err := input.Read(buf[:])
			if n != 0 || err != nil {
				t.Fatalf("partial read = %q, %v; want an empty read", buf[:n], err)
			}
			n, err = input.Read(buf[:])
			if string(buf[:n]) != "\x1b[27u" || err != nil {
				t.Fatalf("expired prefix: %q, %v", buf[:n], err)
			}
			source.chunks = tc.chunks
			input.ready = func(time.Time) bool { return true }
			if tc.name == "expired window" {
				input.tailUntil = time.Now().Add(-time.Second)
			}
			got, err := io.ReadAll(input)
			if string(got) != tc.want || err != nil {
				t.Fatalf("tail = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestMouseInputTruncatedSGRPreservesKeys(t *testing.T) {
	const prefix = "\x1b[<65;32;"
	for _, keys := range []string{"abc\x03", "\x03abc"} {
		source := &mouseInputChunks{chunks: []string{prefix, keys[:len(keys)-1], keys[len(keys)-1:]}}
		input := &mouseInputFramer{source: source, ready: func(time.Time) bool { return true }}
		if got, err := io.ReadAll(input); string(got) != keys || err != nil {
			t.Errorf("following keys = %q, err=%v; want %q", got, err, keys)
		}
	}
}

func TestMouseInputLongPasteYieldsBetweenChunks(t *testing.T) {
	body1, body2 := strings.Repeat("a", 250), strings.Repeat("b", 256)
	source := &mouseInputChunks{chunks: []string{pasteStart + body1, body2, pasteEnd}}
	input := newTerminalMouseInput(os.Stdin)
	defer input.stop()
	input.framer.source = source
	input.framer.ready = func(time.Time) bool { return true }
	var buf [256]byte
	for remaining := 2; remaining >= 1; remaining-- {
		n, err := input.Read(buf[:])
		if n != 0 || err != nil || len(source.chunks) != remaining {
			t.Fatalf("unfinished paste read = %d, %v, remaining chunks = %d; want 0, nil, %d",
				n, err, len(source.chunks), remaining)
		}
		if !input.mu.TryLock() {
			t.Fatal("unfinished paste kept the terminal lock")
		}
		input.mu.Unlock()
	}
	if got, err := io.ReadAll(input); string(got) != pasteStart+body1+body2+pasteEnd || err != nil {
		t.Fatalf("completed paste = %q, err=%v", got, err)
	}
}

func TestMouseInputPollChecksReadyAtDeadline(t *testing.T) {
	var timeouts []int
	if !mouseInputReady(0, time.Now(), func(_ []unix.PollFd, timeout int) (int, error) {
		timeouts = append(timeouts, timeout)
		return 1, nil
	}) || len(timeouts) != 1 || timeouts[0] != 0 {
		t.Fatalf("deadline readiness check: %v", timeouts)
	}
}

func TestMouseInputTerminalHandoffResetsFraming(t *testing.T) {
	input := newTerminalMouseInput(os.Stdin)
	source := &mouseInputChunks{chunks: []string{"\x1b[<65;32;"}}
	input.framer.source, input.framer.pollIdle = source, false
	input.framer.ready = func(time.Time) bool { return false }
	buf := make([]byte, 256)
	if n, err := input.Read(buf); n != 0 || err != nil || len(input.framer.buf) == 0 {
		t.Fatalf("confirmed prefix was not retained: %q, %v", buf[:n], err)
	}
	if r := terminalCommandInput(input); r != os.Stdin || len(input.framer.buf) != 0 {
		t.Fatal("subprocess handoff did not reset the framer")
	}
	source.chunks = []string{"after"}
	if n, err := input.Read(buf); string(buf[:n]) != "after" || err != nil {
		t.Fatalf("old prefix contaminated resumed input: %q, %v", buf[:n], err)
	}
	input.pause(true)
	input.pause(false)
	input.stop()
	if n, err := input.Read(buf); n != 0 || err != io.EOF {
		t.Fatalf("stopped reader returned %q, %v", buf[:n], err)
	}
}
