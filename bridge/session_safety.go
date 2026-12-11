package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"time"
)

type launchKind string

var errSessionLockBusy = errors.New("session is still running")

const (
	newConversation    launchKind = "new"
	resumeConversation launchKind = "resume"
)

func lockSession(id string) (*os.File, error) {
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	if err := ensureHome(root); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(root, "running-"+id+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errSessionLockBusy
		}
		return nil, err
	}
	return f, nil
}

func processGroupActive(group int) bool {
	if group == 0 {
		return false
	}
	if group < 2 {
		return true
	}
	err := syscall.Kill(-group, 0)
	return err == nil || !errors.Is(err, syscall.ESRCH)
}

func sessionComparisonValue(s session) session {
	if s.AutoNameSync {
		s.Name = ""
		s.NameRevision = 0
		s.AutoNamePending = false
	}
	return s
}

func sameSession(a, b session) bool {
	a, b = sessionComparisonValue(a), sessionComparisonValue(b)
	if reflect.DeepEqual(a, b) {
		return true
	}
	// A reassociation includes raw JSON. The SQLite store and the workspace
	// protocol compact it, while other readers can preserve its indentation.
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b)
	return err == nil && bytes.Equal(left, right)
}

func beginRun(expected session, kind launchKind, plan runPlan) error {
	if !sameProfileBinding(expected.Profile, plan.Profile) {
		return ErrProfileIdentity
	}
	return withSessions(func(all []session) ([]session, error) {
		if err := authorizeWorkspaceSessionLaunch(expected, plan.Operation, kind); err != nil {
			return nil, err
		}
		for i := range all {
			if all[i].ID != expected.ID {
				continue
			}
			return all, applySessionRun(&all[i], expected, kind, plan, all)
		}
		return nil, errors.New("session not found")
	})
}

func applySessionRun(s *session, expected session, kind launchKind, plan runPlan, claimants []session) error {
	if !sameSession(*s, expected) {
		return errors.New("session changed; review its details again")
	}
	if s.Archived {
		return errors.New("session is archived; unarchive it before starting or resuming")
	}
	if processGroupActive(s.ProcessGroup) {
		return errors.New("a previous session process is still running or closing")
	}
	if kind == newConversation && s.Started {
		return errors.New("session was already started; use explicit recovery")
	}
	if kind == resumeConversation {
		if s.Recovery != "ready" {
			return errors.New("session identity needs verification before recovery")
		}
		for _, other := range claimants {
			if other.ID != s.ID && ((s.CodexSessionID != "" && other.CodexSessionID == s.CodexSessionID) ||
				(s.Conversation != nil && other.Conversation != nil && s.Conversation.Reference == other.Conversation.Reference)) &&
				(processGroupActive(other.ProcessGroup) || sessionLaunchPending(other)) {
				return errors.New("this conversation is still running in another session")
			}
		}
	}
	now := time.Now().UTC()
	s.Started, s.ProcessGroup, s.StopRequested = true, 0, false
	s.LastStartedAt, s.RunToken, s.CodexHome = &now, plan.Token, plan.Home
	if s.Conversation != nil {
		s.Conversation.LiveReference = nil
	}
	if s.CodexSessionID != "" {
		s.Recovery = "needs_review"
	}
	return nil
}

// The client never started or was reaped before startup could be confirmed.
func undoFailedStart(previous session, plan runPlan, started *session) error {
	return withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == previous.ID {
				expected := previous
				expected.Started, expected.ProcessGroup = true, 0
				expected.LastStartedAt = all[i].LastStartedAt
				expected.RunToken, expected.CodexHome = plan.Token, plan.Home
				if c := expected.Conversation; c != nil && c.LiveReference != nil {
					conversation := *c
					conversation.LiveReference = nil
					expected.Conversation = &conversation
				}
				if expected.CodexSessionID != "" {
					expected.Recovery = "needs_review"
				}
				expected.StopRequested = false
				if started != nil {
					expected = *started
				}
				if !sameSession(all[i], expected) {
					return nil, errors.New("session changed during failed start; review it manually")
				}
				all[i] = previous
				return all, nil
			}
		}
		return nil, errors.New("session not found")
	})
}

func verifySession(expected session, codexID, dir string) error {
	if !validCodexID(codexID) {
		return errors.New("Codex session ID must be a UUID")
	}
	environment, err := sessionClientEnvironment(expected)
	env := environment.Environment
	if err != nil {
		return err
	}
	codexHome := environmentValue(env, "CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(environmentValue(env, "HOME"), ".codex")
	}
	codexHome, err = filepath.Abs(codexHome)
	if err != nil {
		return err
	}
	lock, err := lockSession(expected.ID)
	if err != nil {
		return err
	}
	defer lock.Close()
	return withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID != expected.ID {
				continue
			}
			s := &all[i]
			if !sameSession(*s, expected) {
				return nil, errors.New("session changed; review its details again")
			}
			if s.Archived {
				return nil, errors.New("session is archived; unarchive it before starting or resuming")
			}
			if processGroupActive(s.ProcessGroup) {
				return nil, errors.New("a previous session process is still running or closing")
			}

			if s.Conversation != nil {
				ref := s.Conversation.Reference
				if s.CLI != "codex" || ref.Agent != s.CLI || ref.Kind != "id" || ref.Value != codexID {
					return nil, errors.New("verify cannot replace the saved conversation; inspect show and use reassociate with the original reference, or verify the saved Codex ID")
				}
				if err := neutralReferenceCheck(*s); err != nil {
					return nil, err
				}
				original, err := reviewBaseline(*s)
				if err != nil {
					return nil, err
				}
				s.Reassociations = append(s.Reassociations, reassociationDecision{Original: original, At: time.Now().UTC(), Reference: ref, Reason: "Explicit verify of saved conversation and directory", Accepted: true, Previous: s.Conversation})
				s.Conversation = &conversationEvidence{Reference: ref, Provenance: "reviewed-compatibility", Status: "reviewed"}
				s.IdentityWarning = ""
			}
			s.WorkingDirectory, s.CodexSessionID = dir, codexID
			if s.Conversation == nil {
				s.ConversationIDSource = "manual"
			}
			s.CandidateIDs = nil
			s.Candidates = nil
			s.RunToken = ""
			s.CodexHome = codexHome
			s.ReportedCodexID = ""
			s.Recovery, s.ProcessGroup = "ready", 0
			return all, nil
		}
		return nil, errors.New("session not found")
	})
}

func sessionLaunchPending(s session) bool {
	if !s.Started || s.ProcessGroup != 0 || s.LastStartedAt == nil || s.LastExitAt != nil && !s.LastStartedAt.After(*s.LastExitAt) {
		return false
	}
	root, err := bridgeHome()
	if err != nil {
		return false
	}
	f, err := os.OpenFile(filepath.Join(root, "running-"+s.ID+".lock"), os.O_RDWR, 0600)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}
