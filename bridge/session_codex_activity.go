package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const codexActivityReadLimit = 512 << 10

type codexActivityObserver struct {
	home, thread, path string
	info               os.FileInfo
	lastScan, activity time.Time
}

func (o *codexActivityObserver) latest(s session, now time.Time) time.Time {
	if s.CodexHome == "" || s.LastStartedAt == nil || s.Conversation == nil {
		return time.Time{}
	}
	thread := s.Conversation.Reference.Value
	if o.home != s.CodexHome || o.thread != thread {
		*o = codexActivityObserver{home: s.CodexHome, thread: thread}
	}
	info, err := os.Lstat(o.path)
	if err != nil {
		if now.Sub(o.lastScan) < 500*time.Millisecond {
			return o.activity
		}
		o.lastScan = now
		o.path = locateCodexRolloutPath(o.home, o.thread)
		info, err = os.Lstat(o.path)
	}
	if err != nil || !info.Mode().IsRegular() {
		return time.Time{}
	}
	if o.info == nil || !os.SameFile(o.info, info) || o.info.Size() != info.Size() || !o.info.ModTime().Equal(info.ModTime()) {
		o.activity = latestCodexUserActivity(o.home, o.path, o.thread, info, *s.LastStartedAt, now)
		o.info = info
	}
	return o.activity
}

// Read complete records for the thread that the client identified in its
// rollout header. Only the input event's timestamp leaves the reader.
func latestCodexUserActivity(home, path, thread string, expected os.FileInfo, started, now time.Time) time.Time {
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		return time.Time{}
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil || !isWithinDir(path, filepath.Join(home, "sessions")) && !isWithinDir(path, filepath.Join(home, "archived_sessions")) {
		return time.Time{}
	}
	f, err := openBackupRegular(path)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(expected, info) {
		return time.Time{}
	}
	header, err := bufio.NewReader(io.NewSectionReader(f, 0, codexActivityReadLimit)).ReadBytes('\n')
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			ID             string `json:"id"`
			ForkedFromID   string `json:"forked_from_id"`
			ParentThreadID string `json:"parent_thread_id"`
		} `json:"payload"`
	}
	// Codex can write inherited events into a fork while initializing it.
	if err != nil || json.Unmarshal(header, &meta) != nil || meta.Type != "session_meta" || meta.Payload.ID != thread ||
		meta.Payload.ForkedFromID != "" || meta.Payload.ParentThreadID != "" {
		return time.Time{}
	}
	size := info.Size()
	offset := max(0, size-codexActivityReadLimit)
	tail, err := io.ReadAll(io.NewSectionReader(f, offset, size-offset))
	if err != nil || int64(len(tail)) != size-offset {
		return time.Time{}
	}
	if offset > 0 {
		var before [1]byte
		if _, err := f.ReadAt(before[:], offset-1); err != nil {
			return time.Time{}
		}
		if before[0] != '\n' {
			_, tail, _ = bytes.Cut(tail, []byte{'\n'})
		}
	}
	return latestCodexUserEvent(tail, started, now)
}

func latestCodexUserEvent(tail []byte, started, now time.Time) time.Time {
	type userEvent struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		Payload   struct {
			Type string `json:"type"`
		} `json:"payload"`
	}
	var last time.Time
	for {
		line, rest, complete := bytes.Cut(tail, []byte{'\n'})
		if !complete {
			break
		}
		tail = rest
		if !bytes.Contains(line, []byte(`"user_message"`)) {
			continue
		}
		var event userEvent
		if json.Unmarshal(line, &event) == nil && event.Type == "event_msg" && event.Payload.Type == "user_message" &&
			!event.Timestamp.Before(started) && !event.Timestamp.After(now) && event.Timestamp.After(last) {
			last = event.Timestamp.UTC()
		}
	}
	return last
}

func recordCodexUserActivity(expected session, at time.Time) error {
	if at.IsZero() || expected.LastActivityAt != nil && !at.After(*expected.LastActivityAt) ||
		expected.HerdrSocketIdentity == "" || socketIdentity(expected.HerdrSocket) != expected.HerdrSocketIdentity {
		return nil
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	err = editSessionRecord(root, expected.ID, func(current *session) error {
		if current.RunToken != expected.RunToken || current.CodexHome != expected.CodexHome ||
			current.HerdrSocket != expected.HerdrSocket || current.HerdrSocketIdentity != expected.HerdrSocketIdentity ||
			current.Conversation == nil || current.Conversation.Status != "observed" ||
			current.Conversation.RunToken != current.RunToken || current.Conversation.Reference != expected.Conversation.Reference ||
			current.LastStartedAt == nil || at.Before(*current.LastStartedAt) ||
			current.LastActivityAt != nil && !at.After(*current.LastActivityAt) {
			return nil
		}
		current.LastActivityAt = &at
		return nil
	})
	if errors.Is(err, errSessionNotFound) {
		return nil
	}
	return err
}
