package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/unix"
)

// Expose the terminal for Bubble Tea's raw mode. Omitting os.File.Name lets
// the cancel reader drain buffered input without polling the descriptor first.
type terminalMouseInput struct {
	term.File
	mu      sync.Mutex
	stopped bool
	paused  bool
	framer  mouseInputFramer
}

func newTerminalMouseInput(file *os.File) *terminalMouseInput {
	return &terminalMouseInput{File: file, framer: mouseInputFramer{
		source:   file,
		pollIdle: true,
		ready: func(deadline time.Time) bool {
			return mouseInputReady(file.Fd(), deadline, unix.Poll)
		},
	}}
}

func (r *terminalMouseInput) Read(p []byte) (int, error) {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return 0, io.EOF
	}
	if r.paused {
		r.mu.Unlock()
		time.Sleep(mouseInputPollInterval)
		return 0, nil
	}
	defer r.mu.Unlock()
	return r.framer.Read(p)
}

func (r *terminalMouseInput) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	r.framer.reset()
}

func (r *terminalMouseInput) pause(paused bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paused = paused
	r.framer.reset()
}

const (
	mouseInputPollInterval = 50 * time.Millisecond
	mouseInputCSIWait      = 200 * time.Millisecond
	mouseInputTailWindow   = 400 * time.Millisecond
)

func mouseInputReady(fd uintptr, deadline time.Time, poll func([]unix.PollFd, int) (int, error)) bool {
	fds := [...]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		remaining := max(0, time.Until(deadline))
		n, err := poll(fds[:], int((remaining+time.Millisecond-1)/time.Millisecond))
		if err == nil && n > 0 {
			return true
		}
		// Poll once with zero timeout at the deadline, including after EINTR.
		if remaining == 0 || (err != nil && err != unix.EINTR) {
			return false
		}
	}
}

// Bubble Tea passes its input reader to commands when it releases the
// terminal. Give subprocesses the actual file so os/exec inherits the TTY.
func terminalCommandInput(input io.Reader) io.Reader {
	if framed, ok := input.(*terminalMouseInput); ok {
		framed.pause(false)
		return framed.File
	}
	return input
}

type terminalProcess struct{ *exec.Cmd }

func (c terminalProcess) SetStdin(r io.Reader) {
	r = terminalCommandInput(r)
	if c.Stdin == nil {
		c.Stdin = r
	}
}

func (c terminalProcess) SetStdout(w io.Writer) {
	if c.Stdout == nil {
		c.Stdout = w
	}
}

func (c terminalProcess) SetStderr(w io.Writer) {
	if c.Stderr == nil {
		c.Stderr = w
	}
}

func execTerminalProcess(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
	return tea.Exec(terminalProcess{cmd}, done)
}

const pasteStart, pasteEnd = "\x1b[200~", "\x1b[201~"

// CSI u lets the terminal decoder emit these keys without a second timeout.
const framedEscape, framedAltBracket = "\x1b[27u", "\x1b[91;3u"

type mouseInputFramer struct {
	source   io.Reader
	ready    func(time.Time) bool
	pollIdle bool

	chunk     [256]byte
	buf       []byte
	emit      int
	err       error
	since     time.Time
	tailUntil time.Time
	pasteScan int
}

func (r *mouseInputFramer) reset() {
	*r = mouseInputFramer{source: r.source, ready: r.ready, pollIdle: r.pollIdle}
}

func (r *mouseInputFramer) consume(n int) {
	if n == len(r.buf) {
		r.buf = r.buf[:0]
	} else {
		r.buf = r.buf[n:]
	}
}

func (r *mouseInputFramer) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.emit > 0 {
		return r.emitBytes(p)
	}

	readSource := false
	for {
		limit := max(1, len(p)-1)
		var unit inputUnit
		for end := 0; end < len(r.buf); {
			b := r.buf[end:]
			unit = r.scan(b)
			switch unit.kind {
			case unitReady:
				if end != 0 && end+unit.size > limit {
					r.emit = end
					return r.emitBytes(p)
				}
				end += unit.size
				r.since = time.Time{}
				r.pasteScan = 0
				if end >= limit {
					r.emit = end
					return r.emitBytes(p)
				}
			case unitSeparate:
				if end != 0 {
					r.emit = end
					return r.emitBytes(p)
				}
				return r.emitKey(p, 1, framedEscape)
			case unitDrop:
				if end != 0 {
					r.emit = end
					return r.emitBytes(p)
				}
				r.consume(unit.size)
				r.since = time.Time{}
			case unitWait:
				if r.since.IsZero() {
					r.since = time.Now()
				}
				if end != 0 {
					r.emit = end
					return r.emitBytes(p)
				}
				goto wait
			}
			r.emit = end
		}
		if r.emit > 0 {
			return r.emitBytes(p)
		}
	wait:
		if r.err != nil {
			err := r.err
			r.reset()
			r.err = err
			return 0, err
		}
		if readSource {
			// Return the terminal lock between chunks of an unfinished unit.
			return 0, nil
		}

		now := time.Now()
		pollUntil := now.Add(mouseInputPollInterval)
		var deadline time.Time
		if len(r.buf) > 0 && unit.timeout != 0 {
			deadline = r.since.Add(unit.timeout)
			if deadline.Before(pollUntil) {
				pollUntil = deadline
			}
		}
		if (len(r.buf) > 0 || r.pollIdle) && !r.ready(pollUntil) {
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				if bytes.Equal(r.buf, []byte("\x1b")) || bytes.Equal(r.buf, []byte("\x1b[")) {
					r.tailUntil = time.Now().Add(mouseInputTailWindow)
					if len(r.buf) == 1 {
						return r.emitKey(p, 1, framedEscape)
					}
					return r.emitKey(p, 2, framedAltBracket)
				}
				// An unfinished keyboard control sequence cannot be parsed.
				r.buf, r.since = nil, time.Time{}
			}
			return 0, nil
		}

		n, err := r.source.Read(r.chunk[:])
		readSource = true
		r.err = err // Bubble Tea discards n when Read returns an error.
		if n == 0 && err == nil {
			return 0, nil
		}
		if n != 0 {
			b := r.chunk[:n]
			if len(r.buf) == 0 && time.Now().Before(r.tailUntil) {
				switch {
				case bytes.HasPrefix(b, []byte("[<")) && sgrInputUnit(b, 2).kind != unitDrop:
					r.buf = append(r.buf, '\x1b')
				case b[0] == '<' && sgrInputUnit(b, 1).kind == unitReady:
					r.buf = append(r.buf, '\x1b', '[')
				}
			}
			r.tailUntil = time.Time{} // Only the next nonempty raw read can repair a prefix.
			r.buf = append(r.buf, b...)
		}
	}
}

func (r *mouseInputFramer) emitBytes(p []byte) (int, error) {
	n := copy(p, r.buf[:r.emit])
	r.consume(n)
	r.emit -= n
	return n, nil
}

func (r *mouseInputFramer) emitKey(p []byte, consumed int, sequence string) (int, error) {
	r.buf = slices.Replace(r.buf, 0, consumed, []byte(sequence)...)
	r.emit = len(sequence)
	r.since = time.Time{}
	return r.emitBytes(p)
}

type inputUnitKind uint8

const (
	unitReady inputUnitKind = iota
	unitSeparate
	unitDrop
	unitWait
)

type inputUnit struct {
	kind    inputUnitKind
	size    int
	timeout time.Duration
}

func (r *mouseInputFramer) scan(b []byte) inputUnit {
	if b[0] != '\x1b' {
		return runeInputUnit(b, 0)
	}
	if len(b) == 1 {
		return inputUnit{kind: unitWait, timeout: mouseInputPollInterval}
	}
	prefix := 0
	if b[1] == '\x1b' {
		if len(b) == 2 {
			return inputUnit{kind: unitWait, timeout: mouseInputPollInterval}
		}
		mouse := len(b) > 3 && b[2] == '[' && (b[3] == '<' || b[3] == 'M')
		if b[2] != '[' && b[2] != 'O' || mouse || bytes.HasPrefix(b[1:], []byte(pasteStart)) {
			// Separate Esc from the next mouse report or paste.
			return inputUnit{kind: unitSeparate, size: 1}
		}
		prefix = 1 // Alt plus a CSI or SS3 key.
	}
	seq := b[prefix:]
	switch seq[1] {
	case '[', 'O':
		if len(seq) == 2 {
			return inputUnit{kind: unitWait, timeout: mouseInputCSIWait}
		}
	default:
		return runeInputUnit(b, 1)
	}
	if prefix == 0 && seq[1] == '[' {
		switch seq[2] {
		case '<':
			return sgrInputUnit(seq, 3)
		case 'M':
			for i := 3; i < min(6, len(seq)); i++ {
				if seq[i] == '\x1b' {
					return inputUnit{kind: unitDrop, size: i}
				}
			}
			if len(seq) < 6 {
				return inputUnit{kind: unitWait}
			}
			if seq[3] < 32 || seq[4] < 33 || seq[5] < 33 {
				return inputUnit{kind: unitDrop, size: 6}
			}
			return inputUnit{size: 6}
		case '2':
			if bytes.HasPrefix(seq, []byte(pasteStart)) {
				// Bubble Tea decodes the entire paste as one PasteMsg. Keep its
				// contents opaque, including mouse-shaped bytes and ESC.
				start := max(len(pasteStart), r.pasteScan)
				if i := bytes.Index(seq[start:], []byte(pasteEnd)); i >= 0 {
					return inputUnit{size: start + i + len(pasteEnd)}
				}
				r.pasteScan = len(seq) - len(pasteEnd) + 1
				return inputUnit{kind: unitWait}
			}
		}
	}

	start := 2
	if seq[1] == '[' && (seq[2] == '[' || seq[2] == 'O' && len(seq) > 3) {
		// Linux-console and DECCKM key sequences supported by Bubble Tea.
		start++
	}
	for i := start; i < len(seq); i++ {
		c := seq[i]
		switch {
		case c >= 0x40 && c <= 0x7e:
			return inputUnit{size: prefix + i + 1}
		case c >= 0x20 && c < 0x40:
		default:
			return inputUnit{kind: unitDrop, size: prefix + i}
		}
	}
	return inputUnit{kind: unitWait, timeout: mouseInputCSIWait}
}

func runeInputUnit(b []byte, prefix int) inputUnit {
	if !utf8.FullRune(b[prefix:]) {
		return inputUnit{kind: unitWait}
	}
	_, n := utf8.DecodeRune(b[prefix:])
	return inputUnit{size: prefix + n}
}

func sgrInputUnit(b []byte, start int) inputUnit {
	fields, digits := 1, 0
	for i := start; i < len(b); i++ {
		c := b[i]
		switch {
		case c >= '0' && c <= '9' && digits < 19:
			digits++
		case c == ';' && fields < 3 && digits > 0:
			fields++
			digits = 0
		case (c == 'M' || c == 'm') && fields == 3 && digits > 0:
			return inputUnit{size: i + 1}
		default:
			// Scan the incompatible byte again as ordinary terminal input.
			return inputUnit{kind: unitDrop, size: i}
		}
	}
	return inputUnit{kind: unitWait}
}
