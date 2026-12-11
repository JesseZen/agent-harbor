package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"reflect"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// Record actions share the launch lock so removal cannot race a new launch.
func changeSessionRecord(id string, change func(session) (*session, error)) error {
	if !validID(id) {
		return errors.New("invalid bridge session ID")
	}
	lock, err := lockSession(id)
	if err != nil {
		return err
	}
	defer lock.Close()
	return changeSessionRecordLocked(id, change)
}

func changeSessionRecordLocked(id string, change func(session) (*session, error)) error {
	return withSessions(func(all []session) ([]session, error) {
		for i, s := range all {
			if s.ID != id {
				continue
			}
			next, err := change(s)
			if err != nil {
				return nil, err
			}
			if next == nil {
				return append(all[:i], all[i+1:]...), nil
			}
			all[i] = *next
			return all, nil
		}
		return nil, errors.New("session not found")
	})
}

func editSessionRecord(root, id string, edit func(*session) error) error {
	if err := ensureHome(root); err != nil {
		return err
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return editLiveSessionRecord(root, set, id, edit)
	})
	if live || err != nil {
		return err
	}
	return withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == id {
				return all, edit(&all[i])
			}
		}
		return nil, errSessionNotFound
	})
}

// Manual metadata edits preserve the independent conversation and lifecycle times.
func editSessionMetadata(root, id string, edit func(*session) error) error {
	return editSessionRecord(root, id, trackSessionMetadataChange(edit))
}

func trackSessionMetadataChange(edit func(*session) error) func(*session) error {
	return func(s *session) error {
		before := *s
		if err := edit(s); err != nil {
			return err
		}
		if !reflect.DeepEqual(before, *s) {
			now := time.Now().UTC()
			// A manual edit is a new version even if the wall clock went
			// backwards or the restored row was written by a faster clock.
			if prior := before.MetadataUpdatedAt; prior != nil && !now.After(*prior) {
				now = prior.Add(time.Nanosecond).UTC()
			}
			s.MetadataUpdatedAt = &now
		}
		return nil
	}
}

func validateSessionName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("session name must contain 1–80 characters without control characters")
	}
	return nil
}

func renameSession(id, name string) error {
	if err := validateSessionName(name); err != nil {
		return err
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	return editSessionMetadata(root, id, func(s *session) error {
		setSessionName(s, name)
		return nil
	})
}

func renameSessionReviewed(expected session, name string) error {
	if err := validateSessionName(name); err != nil {
		return err
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	return editSessionMetadata(root, expected.ID, reviewedSessionRename(expected, name))
}

func reviewedSessionRename(expected session, name string) func(*session) error {
	return func(s *session) error {
		if !sameSession(*s, expected) {
			return errors.New("session changed; review again")
		}
		setSessionName(s, name)
		return nil
	}
}

func setSessionName(s *session, name string) {
	name = strings.TrimSpace(name)
	if s.Name != name || s.AutoNameSync || s.AutoNamePending {
		s.NameRevision++
	}
	s.Name = name
	s.AutoNamePending = false
	s.AutoNameSync = false
	s.HerdrAgentName = agentName(s.Name, s.ID)
}

func removeSession(expected session) error {
	if !validID(expected.ID) {
		return errors.New("invalid bridge session ID")
	}
	lock, err := lockSession(expected.ID)
	if err != nil {
		return err
	}
	defer lock.Close()
	return removeSessionLocked(expected)
}

func removeSessionLocked(expected session) error {
	return removeSessionLockedVerifying(expected, sameSession)
}

// The caller owns the record's launch lease. Use the supplied comparator at
// the persistence boundary, not just on a previously loaded projection.
func removeSessionLockedVerifying(expected session, matches func(session, session) bool) error {
	err := changeSessionRecordLocked(expected.ID, func(s session) (*session, error) {
		if !matches(s, expected) {
			return nil, errors.New("session changed; review its details again")
		}
		if processGroupActive(s.ProcessGroup) {
			return nil, errors.New("session is still running; stop it before removing its record")
		}
		return nil, nil
	})
	if err == nil {
		cleanupSessionAGYSnapshots(expected)
		cleanupSessionCodexSnapshots(expected)
		cleanupSessionContextNotices(expected)
	}
	return err
}

func archiveBlockReason(v sessionView) string {
	if v.External {
		return "external sessions cannot be archived"
	}
	if v.Archived {
		return "session is already archived"
	}
	if v.DiscoveryWarning != "" {
		return v.DiscoveryWarning
	}
	if v.Running || v.Runtime.Presence == "observed" || processGroupActive(v.ProcessGroup) || sessionLaunchPending(v.session) {
		return "Cannot archive active, Idle, or Done sessions."
	}
	switch v.Runtime.Presence {
	case "not_started", "historical_exit", "confirmed_exit":
		return ""
	default:
		return "Cannot archive: session exit is not confirmed."
	}
}

func (harborService) SetPinned(expected sessionView, pinned bool) error {
	if expected.External {
		return errors.New("external sessions cannot be pinned")
	}
	if !validID(expected.ID) {
		return errors.New("invalid bridge session ID")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	return editSessionMetadata(root, expected.ID, func(s *session) error {
		s.Pinned = pinned
		return saveSessionOrganization(root, s)
	})
}

// Archive re-verifies live runtime state under the session lock without
// stopping processes, touching client history, or altering conversation/route bindings.
func (harborService) Archive(expected sessionView) error {
	if expected.External {
		return errors.New("external sessions cannot be archived")
	}
	if !validID(expected.ID) {
		return errors.New("invalid bridge session ID")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	lock, err := lockSession(expected.ID)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := reviewSessionArchive(context.Background(), expected.session); err != nil {
		return err
	}
	return editSessionMetadata(root, expected.ID, func(s *session) error {
		if err := setSessionArchived(s, expected.session, true); err != nil {
			return err
		}
		return saveSessionOrganization(root, s)
	})
}

func reviewSessionArchive(ctx context.Context, expected session) error {
	current, _, err := currentRuntimeContext(ctx, expected.ID)
	if err != nil {
		return err
	}
	if !sameSession(current.session, expected) {
		return errors.New("session changed; refresh and try again")
	}
	if reason := archiveBlockReason(current); reason != "" {
		return errors.New(reason)
	}
	return nil
}

func (harborService) Unarchive(expected sessionView) error {
	if expected.External {
		return errors.New("external sessions cannot be unarchived")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	if !validID(expected.ID) {
		return errors.New("invalid bridge session ID")
	}
	lock, err := lockSession(expected.ID)
	if err != nil {
		return err
	}
	defer lock.Close()
	return editSessionMetadata(root, expected.ID, func(s *session) error {
		if err := setSessionArchived(s, expected.session, false); err != nil {
			return err
		}
		return saveSessionOrganization(root, s)
	})
}

func setSessionArchived(s *session, expected session, archived bool) error {
	if !sameSession(*s, expected) {
		return errors.New("session changed; refresh and try again")
	}
	if !archived {
		if !s.Archived {
			return errors.New("session is not archived")
		}
		s.Archived, s.ArchivedAt = false, nil
		return nil
	}
	if processGroupActive(s.ProcessGroup) {
		return errors.New("session is still running; stop it before archiving")
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	s.Archived, s.ArchivedAt = true, &now
	return nil
}

func saveSessionOrganization(root string, s *session) error {
	return setSessionOrgState(root, s.ID, sessionOrgState{Pinned: s.Pinned, Archived: s.Archived, ArchivedAt: s.ArchivedAt})
}

func recordCommand(args []string) error {
	if args[0] == "rename" {
		if len(args) != 3 {
			return errors.New("usage: rename SESSION_ID NAME")
		}
		return appService.Rename(args[1], args[2])
	}
	flags := flag.NewFlagSet("remove", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	yes := flags.Bool("yes", false, "confirm record removal")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 1 {
		return errors.New("usage: remove [--yes] SESSION_ID")
	}
	view, err := appService.Get(flags.Arg(0))
	s := view.session
	if err != nil {
		return err
	}
	if !*yes {
		fmt.Printf("Remove %q from Harbor? Codex history is kept. Type yes: ", s.Name)
		var reply string
		if _, err := fmt.Scanln(&reply); err != nil || reply != "yes" {
			return errors.New("removal cancelled")
		}
	}
	return appService.Remove(sessionApproval{Session: s, Observation: &view.Runtime, Confirmed: true})
}

// Herdr requires unique ASCII agent handles of at most 32 characters.
func agentName(name, id string) string {
	var out strings.Builder
	for _, c := range strings.ToLower(name) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			out.WriteRune(c)
		} else if out.Len() > 0 && !strings.HasSuffix(out.String(), "-") {
			out.WriteByte('-')
		}
		if out.Len() >= 23 {
			break
		}
	}
	base := strings.Trim(out.String(), "-")
	if base == "" || base[0] < 'a' || base[0] > 'z' {
		base = "session"
	}
	if len(id) >= 8 {
		return base + "-" + id[:8]
	}
	return base
}
