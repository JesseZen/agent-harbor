//go:build linux || darwin

package main

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/unix"
)

func shouldEnableInBandResize() bool {
	if raw, ok := os.LookupEnv("AGENT_HARBOR_INBAND_RESIZE"); ok {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "0", "false", "no", "off":
			return false
		case "1", "true", "yes", "on":
			return true
		}
	}
	return os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CLIENT") != ""
}

type inBandResizeKind int

const (
	inBandResizeMode2048 inBandResizeKind = iota + 1
	inBandResizeCSI18
	inBandResizeDSR6n
)

type inBandResizeEvent struct {
	Kind inBandResizeKind
	Rows uint16
	Cols uint16
	PxW  uint16
	PxH  uint16
}

// Stream parser that extracts terminal in-band resize reports while passing
// every normal keystroke, arrow key, mouse report, and UTF-8 sequence untouched.
type inBandResizeParser struct {
	buf             []byte
	acceptMode2048  bool
	acceptCSI18     bool
	acceptDSR6n     bool
}

func (p *inBandResizeParser) hasPending() bool {
	return len(p.buf) > 0
}

func (p *inBandResizeParser) flush() []byte {
	if len(p.buf) == 0 {
		return nil
	}
	out := append([]byte(nil), p.buf...)
	p.buf = p.buf[:0]
	return out
}

func (p *inBandResizeParser) feed(data []byte) (forward []byte, events []inBandResizeEvent) {
	for _, b := range data {
		if len(p.buf) == 0 {
			if b == 0x1b && (p.acceptMode2048 || p.acceptCSI18 || p.acceptDSR6n) {
				p.buf = append(p.buf, b)
				continue
			}
			forward = append(forward, b)
			continue
		}

		// Currently buffering a potential CSI resize reply starting with ESC.
		if len(p.buf) == 1 {
			if b == '[' {
				p.buf = append(p.buf, b)
				continue
			}
			forward = append(forward, p.buf...)
			p.buf = p.buf[:0]
			if b == 0x1b {
				p.buf = append(p.buf, b)
			} else {
				forward = append(forward, b)
			}
			continue
		}

		// After ESC [, only digits and ';' can appear before final 't' or 'R'.
		if (b >= '0' && b <= '9') || b == ';' {
			if len(p.buf) < 40 {
				p.buf = append(p.buf, b)
				continue
			}
			forward = append(forward, p.buf...)
			p.buf = p.buf[:0]
			forward = append(forward, b)
			continue
		}

		if b == 't' || b == 'R' {
			params := string(p.buf[2:])
			if ev, ok := p.matchCSI(params, b); ok {
				events = append(events, ev)
				p.buf = p.buf[:0]
				continue
			}
		}

		// Not one of our resize reports — forward everything intact.
		forward = append(forward, p.buf...)
		p.buf = p.buf[:0]
		if b == 0x1b {
			p.buf = append(p.buf, b)
		} else {
			forward = append(forward, b)
		}
	}
	return forward, events
}

func (p *inBandResizeParser) matchCSI(params string, final byte) (inBandResizeEvent, bool) {
	parts := strings.Split(params, ";")
	parseDim := func(s string) (uint16, bool) {
		if s == "" {
			return 0, false
		}
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 || v > 1000 {
			return 0, false
		}
		return uint16(v), true
	}
	parsePx := func(s string) uint16 {
		v, err := strconv.Atoi(s)
		if err != nil || v < 0 || v > 65535 {
			return 0
		}
		return uint16(v)
	}

	switch final {
	case 't':
		// Mode 2048: ESC [ 48 ; rows ; cols ; px_h ; px_w t  (or 3 fields)
		if p.acceptMode2048 && len(parts) >= 3 && parts[0] == "48" {
			rows, okR := parseDim(parts[1])
			cols, okC := parseDim(parts[2])
			if !okR || !okC {
				return inBandResizeEvent{}, false
			}
			var pxH, pxW uint16
			if len(parts) >= 5 {
				pxH = parsePx(parts[3])
				pxW = parsePx(parts[4])
			}
			return inBandResizeEvent{Kind: inBandResizeMode2048, Rows: rows, Cols: cols, PxW: pxW, PxH: pxH}, true
		}
		// CSI 18t reply: ESC [ 8 ; rows ; cols t
		if p.acceptCSI18 && len(parts) == 3 && parts[0] == "8" {
			rows, okR := parseDim(parts[1])
			cols, okC := parseDim(parts[2])
			if !okR || !okC {
				return inBandResizeEvent{}, false
			}
			return inBandResizeEvent{Kind: inBandResizeCSI18, Rows: rows, Cols: cols}, true
		}
	case 'R':
		// DSR 6n reply: ESC [ rows ; cols R
		if p.acceptDSR6n && len(parts) == 2 {
			rows, okR := parseDim(parts[0])
			cols, okC := parseDim(parts[1])
			if !okR || !okC {
				return inBandResizeEvent{}, false
			}
			return inBandResizeEvent{Kind: inBandResizeDSR6n, Rows: rows, Cols: cols}, true
		}
	}
	return inBandResizeEvent{}, false
}

// Run interactive Herdr attach behind a lightweight local PTY shim when over SSH
// so gateways that drop SSH window-change (SIGWINCH) still propagate real terminal
// resizes (Mode 2048 push, CSI 18t query, or quiet DSR 6n fallback) into Herdr.
func runHerdrInteractive(cmd *exec.Cmd) error {
	if !shouldEnableInBandResize() || !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	}

	master, slave, err := openPTYPair()
	if err != nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	}

	oldState, err := term.MakeRaw(os.Stdin.Fd())
	if err != nil {
		_ = master.Close()
		_ = slave.Close()
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	}

	var (
		sizeMu          sync.Mutex
		lastWS          unix.Winsize
		outMu           sync.Mutex
		lastOutUnixNano atomic.Int64
		seenKernelWinch atomic.Bool
		seenMode2048    atomic.Bool
		seenCSI18       atomic.Bool
		csi18UntilNano  atomic.Int64
		dsr6nUntilNano  atomic.Int64
	)
	lastOutUnixNano.Store(time.Now().UnixNano())

	if ws, wsErr := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); wsErr == nil && ws != nil && ws.Row > 0 && ws.Col > 0 {
		lastWS = *ws
		_ = unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, ws)
	}

	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = term.Restore(os.Stdin.Fd(), oldState)
		_ = master.Close()
		_ = slave.Close()
		return err
	}
	_ = slave.Close()

	childPID := cmd.Process.Pid
	applySize := func(rows, cols, pxW, pxH uint16) {
		if rows == 0 || cols == 0 {
			return
		}
		sizeMu.Lock()
		changed := lastWS.Row != rows || lastWS.Col != cols || (pxW > 0 && lastWS.Xpixel != pxW) || (pxH > 0 && lastWS.Ypixel != pxH)
		if changed {
			ws := unix.Winsize{
				Row:    rows,
				Col:    cols,
				Xpixel: pxW,
				Ypixel: pxH,
			}
			if ws.Xpixel == 0 {
				ws.Xpixel = lastWS.Xpixel
			}
			if ws.Ypixel == 0 {
				ws.Ypixel = lastWS.Ypixel
			}
			lastWS = ws
			_ = unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &ws)
			_ = syscall.Kill(-childPID, syscall.SIGWINCH)
		}
		sizeMu.Unlock()
	}

	writeOuter := func(b []byte) error {
		outMu.Lock()
		_, wErr := os.Stdout.Write(b)
		outMu.Unlock()
		return wErr
	}

	done := make(chan struct{})
	defer func() {
		close(done)
		// Disable Mode 2048 before restoring terminal attributes.
		_ = writeOuter([]byte("\x1b[?2048l"))
		_ = term.Restore(os.Stdin.Fd(), oldState)
		_ = master.Close()
	}()

	// Enable Mode 2048 in-band resize notifications immediately.
	_ = writeOuter([]byte("\x1b[?2048h"))

	// Forward real kernel SIGWINCH when the SSH server/gateway supports it.
	winchCh := make(chan os.Signal, 2)
	signal.Notify(winchCh, syscall.SIGWINCH)
	defer signal.Stop(winchCh)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-winchCh:
				if ws, wsErr := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); wsErr == nil && ws != nil && ws.Row > 0 && ws.Col > 0 {
					sizeMu.Lock()
					prevRow, prevCol := lastWS.Row, lastWS.Col
					sizeMu.Unlock()
					if ws.Row != prevRow || ws.Col != prevCol {
						seenKernelWinch.Store(true)
						applySize(ws.Row, ws.Col, ws.Xpixel, ws.Ypixel)
					}
				}
			}
		}
	}()

	// Child PTY -> outer stdout.
	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		buf := make([]byte, 32*1024)
		for {
			n, rErr := master.Read(buf)
			if n > 0 {
				lastOutUnixNano.Store(time.Now().UnixNano())
				if writeOuter(buf[:n]) != nil {
					return
				}
			}
			if rErr != nil {
				return
			}
		}
	}()

	// Outer stdin -> parser -> child PTY.
	type stdinChunk struct {
		data []byte
		err  error
	}
	stdinCh := make(chan stdinChunk, 16)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rErr := os.Stdin.Read(buf)
			if n > 0 {
				cp := append([]byte(nil), buf[:n]...)
				select {
				case stdinCh <- stdinChunk{data: cp}:
				case <-done:
					return
				}
			}
			if rErr != nil {
				select {
				case stdinCh <- stdinChunk{err: rErr}:
				case <-done:
				}
				return
			}
		}
	}()

	go func() {
		parser := inBandResizeParser{acceptMode2048: true}
		var flushTimer *time.Timer
		var flushC <-chan time.Time
		stopFlush := func() {
			if flushTimer != nil {
				if !flushTimer.Stop() {
					select {
					case <-flushTimer.C:
					default:
					}
				}
				flushC = nil
			}
		}
		defer stopFlush()

		for {
			select {
			case <-done:
				return
			case <-flushC:
				flushC = nil
				if pending := parser.flush(); len(pending) > 0 {
					_, _ = master.Write(pending)
				}
			case chunk := <-stdinCh:
				if len(chunk.data) > 0 {
					nowNano := time.Now().UnixNano()
					parser.acceptCSI18 = nowNano <= csi18UntilNano.Load()
					parser.acceptDSR6n = nowNano <= dsr6nUntilNano.Load()
					fwd, evs := parser.feed(chunk.data)
					for _, ev := range evs {
						switch ev.Kind {
						case inBandResizeMode2048:
							seenMode2048.Store(true)
						case inBandResizeCSI18:
							seenCSI18.Store(true)
						}
						applySize(ev.Rows, ev.Cols, ev.PxW, ev.PxH)
					}
					if len(fwd) > 0 {
						if _, wErr := master.Write(fwd); wErr != nil {
							return
						}
					}
					if parser.hasPending() {
						if flushTimer == nil {
							flushTimer = time.NewTimer(25 * time.Millisecond)
						} else {
							stopFlush()
							flushTimer.Reset(25 * time.Millisecond)
						}
						flushC = flushTimer.C
					} else {
						stopFlush()
					}
				}
				if chunk.err != nil {
					if pending := parser.flush(); len(pending) > 0 {
						_, _ = master.Write(pending)
					}
					if chunk.err != io.EOF {
						return
					}
					return
				}
			}
		}
	}()

	// Periodic fallback prober (stops automatically once kernel SIGWINCH or Mode 2048 works).
	go func() {
		// Initial CSI 18t probe right after attach to detect terminal capability without moving cursor.
		initTimer := time.NewTimer(150 * time.Millisecond)
		select {
		case <-done:
			initTimer.Stop()
			return
		case <-initTimer.C:
		}
		if !seenKernelWinch.Load() && !seenMode2048.Load() {
			csi18UntilNano.Store(time.Now().Add(600 * time.Millisecond).UnixNano())
			_ = writeOuter([]byte("\x1b[18t"))
		}

		ticker := time.NewTicker(1200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if seenKernelWinch.Load() || seenMode2048.Load() {
					return
				}
				if seenCSI18.Load() {
					csi18UntilNano.Store(time.Now().Add(500 * time.Millisecond).UnixNano())
					_ = writeOuter([]byte("\x1b[18t"))
					continue
				}
				// Universal fallback for terminals without Mode 2048 or CSI 18t (e.g. mobile SSH apps):
				// only query when stdout has been quiet >= 350ms, in one atomic write so cursor never flickers.
				if time.Since(time.Unix(0, lastOutUnixNano.Load())) < 350*time.Millisecond {
					continue
				}
				dsr6nUntilNano.Store(time.Now().Add(300 * time.Millisecond).UnixNano())
				_ = writeOuter([]byte("\x1b7\x1b[9999;9999H\x1b[6n\x1b8"))
			}
		}
	}()

	waitErr := cmd.Wait()
	// Give stdout copy a brief moment to drain final screen restore sequences from Herdr.
	select {
	case <-stdoutDone:
	case <-time.After(150 * time.Millisecond):
	}
	return waitErr
}
