package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Codex 0.169.0 writes names to this append-only metadata index. Read only
// the bound home, never conversation messages or a screen.
func codexNameIndex(s session) map[string]string {
	if s.CLI != "codex" {
		return nil
	}
	e, err := sessionClientEnvironment(s)
	if err != nil {
		return nil
	}
	home := environmentValue(e.Environment, "CODEX_HOME")
	if home == "" {
		home = filepath.Join(environmentValue(e.Environment, "HOME"), ".codex")
	}
	if !filepath.IsAbs(home) || s.CodexHome == "" || filepath.Clean(home) != filepath.Clean(s.CodexHome) {
		return nil
	}
	f, err := os.Open(filepath.Join(home, "session_index.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	// Bound the work on each observation; older names outside the tail can wait
	// for a later Codex update or an explicit manual rename.
	const limit = int64(4 << 20)
	start := max(int64(0), info.Size()-limit)
	r := bufio.NewReader(io.NewSectionReader(f, start, info.Size()-start))
	if start > 0 {
		_, _ = r.ReadString('\n')
	}
	names := map[string]string{}
	for {
		line, err := r.ReadString('\n')
		if err != nil { // An unfinished append is not a published title.
			break
		}
		var entry struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal([]byte(line), &entry) == nil && validCodexID(entry.ID) {
			name := strings.TrimSpace(entry.Name)
			if validateSessionName(name) == nil {
				names[entry.ID] = name
			} else {
				delete(names, entry.ID)
			}
		}
	}
	return names
}

// Herdr strips Codex's activity glyph from the OSC title. Match a complete
// index name, optionally followed by Codex's " | project" suffix. Never select
// the newest index row: several Conversations may share this Profile.
func codexTerminalName(names map[string]string, title string) string {
	matched := ""
	for _, name := range names {
		if title == name || strings.HasPrefix(title, name+" | ") {
			if matched != "" && matched != name {
				return ""
			}
			matched = name
		}
	}
	return matched
}

func codexNameForPane(names map[string]string, ref *herdrIdentity, title string) string {
	matchedTitle := codexTerminalName(names, title)
	if ref != nil {
		if ref.Agent != "codex" || ref.Kind != "id" || !validCodexID(ref.Value) {
			return ""
		}
		name := names[ref.Value]
		if name != "" && (title == name || strings.HasPrefix(title, name+" | ")) {
			return name
		}
		return matchedTitle
	}
	return matchedTitle
}

// Runs from the existing identity observer. Persisting the policy makes
// restart/resume preserve both automatic and later manual choices.
func captureAutomaticSessionName(id, token string) {
	s, err := getSession(id)
	if err != nil || s.RunToken != token {
		return
	}
	syncAutomaticSessionName(s)
}

func syncAutomaticSessionName(s session) {
	if !(s.AutoNameSync || s.AutoNamePending) {
		return
	}
	id, token := s.ID, s.RunToken
	if s.CLI == agyClient {
		captureAutomaticAGYSessionName(s, id, token)
		return
	}
	names := codexNameIndex(s)
	if len(names) == 0 {
		return
	}
	observed := s.Conversation != nil && s.Conversation.Status == "observed" && !retiredCodexIdentity(s) &&
		s.Conversation.RunToken == token && s.Conversation.Pane == s.HerdrPane &&
		s.Conversation.SocketIdentity == s.HerdrSocketIdentity && s.Conversation.Reference.Agent == s.CLI && s.Conversation.Reference.Kind == "id"
	_ = withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID != id {
				continue
			}
			if !sameSession(all[i], s) || s.HerdrSocketIdentity == "" || socketIdentity(s.HerdrSocket) != s.HerdrSocketIdentity {
				return nil, nil
			}
			var pane struct {
				Pane struct {
					ID  string `json:"pane_id"`
					Tab string `json:"tab_id"`
					paneManualLabels
					Reference *herdrIdentity `json:"agent_session"`
					Client    string         `json:"agent"`
					Terminal  string         `json:"terminal_id"`
					Workspace string         `json:"workspace_id"`
					Title     string         `json:"terminal_title_stripped"`
				} `json:"pane"`
			}
			if agentRPC(s.HerdrSocket, "pane.get", map[string]any{"pane_id": s.HerdrPane}, &pane) != nil ||
				pane.Pane.ID != s.HerdrPane || pane.Pane.Tab != s.HerdrTab {
				return nil, nil
			}
			name := ""
			if observed {
				if conversationAssociationWarning(s, pane.Pane.Reference) != "" {
					return nil, nil
				}
				if pane.Pane.Reference == nil {
					return nil, nil
				}
				name = codexNameForPane(names, pane.Pane.Reference, pane.Pane.Title)
				if name != "" && name != names[s.Conversation.Reference.Value] {
					views := make([]sessionView, len(all))
					for j := range all {
						views[j].session = all[j]
					}
					agent := herdrAgent{Pane: pane.Pane.ID, Tab: pane.Pane.Tab, Client: pane.Pane.Client, Terminal: pane.Pane.Terminal, Workspace: pane.Pane.Workspace, Reference: pane.Pane.Reference}
					if verifiedForegroundRun(context.Background(), s.HerdrSocket, s.HerdrSocketIdentity, agent, views) != i {
						return nil, nil
					}
				}
			} else {
				views := make([]sessionView, len(all))
				for j := range all {
					views[j].session = all[j]
				}
				agent := herdrAgent{Pane: pane.Pane.ID, Tab: pane.Pane.Tab, Client: pane.Pane.Client, Terminal: pane.Pane.Terminal, Workspace: pane.Pane.Workspace, Reference: pane.Pane.Reference}
				if verifiedForegroundRun(context.Background(), s.HerdrSocket, s.HerdrSocketIdentity, agent, views) != i {
					return nil, nil
				}
				name = codexNameForPane(names, pane.Pane.Reference, pane.Pane.Title)
			}
			if name == "" {
				return nil, nil
			}
			var tab struct {
				Tab struct {
					ID    string `json:"tab_id"`
					Label string `json:"label"`
				} `json:"tab"`
			}
			if agentRPC(s.HerdrSocket, "tab.get", map[string]any{"tab_id": s.HerdrTab}, &tab) != nil || tab.Tab.ID != s.HerdrTab {
				return nil, nil
			}
			paneMatches := pane.Pane.Label == "" || pane.Pane.Label == s.Name || pane.Pane.Label == name
			tabMatches := herdrTabLabelMatches(tab.Tab.Label, s.Name, name)
			pending, err := pendingWorkspaceCodexLabels(s, pane.Pane.Terminal)
			if err != nil {
				return nil, err
			}
			if pending.Launch != nil {
				initialPane, initialTab := pending.launchLabelsMatch(pane.Pane.paneManualLabels)
				paneMatches = initialPane || pane.Pane.Label == name
				if pending.Launch.TabLabel {
					tabMatches = initialTab || (pane.Pane.TabCustomLabel != nil && *pane.Pane.TabCustomLabel == herdrTabLabel(name))
				}
			}
			if !paneMatches || !tabMatches {
				// A name set directly in Herdr takes precedence too.
				all[i].AutoNamePending = false
				all[i].AutoNameSync = false
				return all, nil
			}
			tabName := herdrTabLabel(name)
			if all[i].Name == name && !all[i].AutoNamePending && pane.Pane.Label == name && tab.Tab.Label == tabName {
				return nil, nil
			}
			var result map[string]any
			if err := agentRPC(s.HerdrSocket, "pane.rename", map[string]any{"pane_id": s.HerdrPane, "label": name}, &result); err != nil {
				return nil, err
			}
			if err := agentRPC(s.HerdrSocket, "tab.rename", map[string]any{"tab_id": s.HerdrTab, "label": tabName}, &result); err != nil {
				return nil, err
			}
			if all[i].Name != name {
				all[i].NameRevision++
			}
			all[i].Name = name
			all[i].AutoNamePending = false
			return all, nil
		}
		return nil, nil
	})
}

func validAGYAnnotationID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

// agyAnnotationTitle reads only the top-level title field from Antigravity
// CLI's per-conversation annotation metadata (<history>/annotations/<id>.pbtxt).
// It never reads transcripts, SQLite stores, or credentials, and never supplies
// recovery identity.
func agyAnnotationTitle(s session, convID string) string {
	if s.CLI != agyClient || s.AGYEnvironment == nil || s.AGYEnvironment.HistoryIdentity == "" || !validAGYAnnotationID(convID) {
		return ""
	}
	e, err := sessionClientEnvironment(s)
	if err != nil || e.Kind != profileExisting || e.Home == "" || !filepath.IsAbs(e.Home) {
		return ""
	}
	historyID, err := profileDirectory(e.Home, false)
	if err != nil || !directoryIdentityMatches(s.AGYEnvironment.HistoryIdentity, historyID) {
		return ""
	}
	annDir := filepath.Join(e.Home, "annotations")
	if _, err := profileDirectory(annDir, false); err != nil {
		return ""
	}
	path := filepath.Join(annDir, convID+".pbtxt")
	const limit = int64(64 << 10)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(info, finfo) || finfo.Size() > limit {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return ""
	}
	return sanitizeAGYAutoTitle(parseAGYAnnotationTitle(data))
}

func skipPrototextSpaceAndComments(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '#':
			for i < len(data) && data[i] != '\n' {
				i++
			}
		default:
			return i
		}
	}
	return i
}

func decodePrototextHex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func decodePrototextHexDigits(data []byte, i, count int) (rune, int, bool) {
	if i+count > len(data) {
		return 0, 0, false
	}
	var val rune
	for k := 0; k < count; k++ {
		d, ok := decodePrototextHex(data[i+k])
		if !ok {
			return 0, 0, false
		}
		val = (val << 4) | rune(d)
	}
	return val, i + count, true
}

func decodePrototextString(data []byte, start int) ([]byte, int, bool) {
	if start >= len(data) || (data[start] != '"' && data[start] != '\'') {
		return nil, 0, false
	}
	quote := data[start]
	i := start + 1
	out := make([]byte, 0, 64)
	for i < len(data) {
		c := data[i]
		if c == quote {
			return out, i + 1, true
		}
		if c == '\n' || c == '\r' {
			return nil, 0, false
		}
		if c != '\\' {
			out = append(out, c)
			i++
			continue
		}
		i++
		if i >= len(data) {
			return nil, 0, false
		}
		switch data[i] {
		case 'a':
			out = append(out, '\a')
			i++
		case 'b':
			out = append(out, '\b')
			i++
		case 'f':
			out = append(out, '\f')
			i++
		case 'n':
			out = append(out, '\n')
			i++
		case 'r':
			out = append(out, '\r')
			i++
		case 't':
			out = append(out, '\t')
			i++
		case 'v':
			out = append(out, '\v')
			i++
		case '\\', '"', '\'', '?':
			out = append(out, data[i])
			i++
		case '0', '1', '2', '3', '4', '5', '6', '7':
			val := 0
			for k := 0; k < 3 && i < len(data) && data[i] >= '0' && data[i] <= '7'; k++ {
				val = val*8 + int(data[i]-'0')
				i++
			}
			if val > 0xff {
				return nil, 0, false
			}
			out = append(out, byte(val))
		case 'x', 'X':
			i++
			val := 0
			digits := 0
			for digits < 2 && i < len(data) {
				d, ok := decodePrototextHex(data[i])
				if !ok {
					break
				}
				val = (val << 4) | int(d)
				i++
				digits++
			}
			if digits == 0 {
				return nil, 0, false
			}
			out = append(out, byte(val))
		case 'u':
			r1, next, ok := decodePrototextHexDigits(data, i+1, 4)
			if !ok {
				return nil, 0, false
			}
			i = next
			if utf16.IsSurrogate(r1) {
				if r1 >= 0xDC00 || i+2 > len(data) || data[i] != '\\' || data[i+1] != 'u' {
					return nil, 0, false
				}
				r2, next2, ok := decodePrototextHexDigits(data, i+2, 4)
				if !ok || r2 < 0xDC00 || r2 > 0xDFFF {
					return nil, 0, false
				}
				i = next2
				r1 = utf16.DecodeRune(r1, r2)
			}
			out = utf8.AppendRune(out, r1)
		case 'U':
			r, next, ok := decodePrototextHexDigits(data, i+1, 8)
			if !ok || r > unicode.MaxRune || utf16.IsSurrogate(r) {
				return nil, 0, false
			}
			i = next
			out = utf8.AppendRune(out, r)
		default:
			return nil, 0, false
		}
	}
	return nil, 0, false
}

// parseAGYAnnotationTitle extracts the top-level protobuf text format string
// field "title" from ConversationAnnotations (.pbtxt). Malformed or truncated
// files return an empty string.
func parseAGYAnnotationTitle(data []byte) string {
	depth := 0
	found := ""
	i := 0
	for i < len(data) {
		i = skipPrototextSpaceAndComments(data, i)
		if i >= len(data) {
			break
		}
		c := data[i]
		switch c {
		case '{', '<':
			depth++
			i++
		case '}', '>':
			if depth == 0 {
				return ""
			}
			depth--
			i++
		case '"', '\'':
			_, next, ok := decodePrototextString(data, i)
			if !ok {
				return ""
			}
			i = next
		case ',', ';', ':', '[', ']':
			i++
		default:
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
				start := i
				for i < len(data) && ((data[i] >= 'a' && data[i] <= 'z') || (data[i] >= 'A' && data[i] <= 'Z') || (data[i] >= '0' && data[i] <= '9') || data[i] == '_') {
					i++
				}
				ident := string(data[start:i])
				if depth == 0 && ident == "title" {
					j := skipPrototextSpaceAndComments(data, i)
					if j < len(data) && data[j] == ':' {
						j = skipPrototextSpaceAndComments(data, j+1)
						if j >= len(data) || (data[j] != '"' && data[j] != '\'') {
							return ""
						}
						var buf []byte
						for j < len(data) && (data[j] == '"' || data[j] == '\'') {
							part, next, ok := decodePrototextString(data, j)
							if !ok {
								return ""
							}
							buf = append(buf, part...)
							j = skipPrototextSpaceAndComments(data, next)
						}
						if !utf8.Valid(buf) {
							return ""
						}
						found = string(buf)
						i = j
					}
				}
			} else {
				// Skip numbers, signs, or other scalar punctuation tokens.
				i++
			}
		}
	}
	if depth != 0 {
		return ""
	}
	return found
}

func captureAutomaticAGYSessionName(s session, id, token string) {
	if s.CLI != agyClient || token == "" || s.RunToken != token {
		return
	}
	snap := loadSessionAGYStatus(s)
	if snap != nil && (snap.RunToken != token || snap.SessionID != id) {
		snap = nil
	}
	savedConvID := ""
	if s.Conversation != nil && s.Conversation.Reference.Value != "" {
		savedConvID = s.Conversation.Reference.Value
	}
	// Never auto-sync title if statusLine reports a different conversation ID than the saved reference.
	if snap != nil && snap.ConversationID != "" && savedConvID != "" && snap.ConversationID != savedConvID {
		return
	}
	convID := ""
	if snap != nil {
		convID = snap.ConversationID
	}
	if convID == "" && s.Conversation != nil && s.Conversation.Status == "observed" &&
		s.Conversation.RunToken == token && s.Conversation.Pane == s.HerdrPane &&
		s.Conversation.SocketIdentity == s.HerdrSocketIdentity &&
		validClientReference(agyClient, s.Conversation.Reference) {
		convID = s.Conversation.Reference.Value
	}
	name := ""
	if snap != nil {
		name = sanitizeAGYAutoTitle(snap.ConversationTitle)
	}
	if name == "" && convID != "" {
		name = agyAnnotationTitle(s, convID)
	}
	if name == "" {
		return
	}
	_ = withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID != id {
				continue
			}
			if !(all[i].AutoNameSync || all[i].AutoNamePending) || !sameSession(all[i], s) || s.HerdrSocketIdentity == "" || socketIdentity(s.HerdrSocket) != s.HerdrSocketIdentity {
				return nil, nil
			}
			// Never auto-sync title if statusLine or annotation fallback disagrees with the saved reference.
			if snap != nil && snap.ConversationID != "" && all[i].Conversation != nil && all[i].Conversation.Reference.Value != "" && snap.ConversationID != all[i].Conversation.Reference.Value {
				return nil, nil
			}
			if convID != "" && all[i].Conversation != nil && all[i].Conversation.Reference.Value != "" && convID != all[i].Conversation.Reference.Value {
				return nil, nil
			}
			var pane struct {
				Pane struct {
					ID        string         `json:"pane_id"`
					Tab       string         `json:"tab_id"`
					Label     string         `json:"label"`
					Reference *herdrIdentity `json:"agent_session"`
					Client    string         `json:"agent"`
					Terminal  string         `json:"terminal_id"`
					Workspace string         `json:"workspace_id"`
				} `json:"pane"`
			}
			if agentRPC(s.HerdrSocket, "pane.get", map[string]any{"pane_id": s.HerdrPane}, &pane) != nil ||
				pane.Pane.ID != s.HerdrPane || pane.Pane.Tab != s.HerdrTab {
				return nil, nil
			}
			if conversationAssociationWarningWithAGYStatus(all[i], pane.Pane.Reference, snap) != "" {
				return nil, nil
			}
			if pane.Pane.Reference != nil && convID != "" && pane.Pane.Reference.Value != convID && !agySubagentReferenceSuppressed(all[i], pane.Pane.Reference, snap) {
				return nil, nil
			}
			views := make([]sessionView, len(all))
			for j := range all {
				views[j].session = all[j]
			}
			agent := herdrAgent{
				Pane:      pane.Pane.ID,
				Tab:       pane.Pane.Tab,
				Client:    pane.Pane.Client,
				Terminal:  pane.Pane.Terminal,
				Workspace: pane.Pane.Workspace,
				Reference: pane.Pane.Reference,
			}
			if verifiedForegroundRun(context.Background(), s.HerdrSocket, s.HerdrSocketIdentity, agent, views) != i {
				return nil, nil
			}
			var tab struct {
				Tab struct {
					ID    string `json:"tab_id"`
					Label string `json:"label"`
				} `json:"tab"`
			}
			if agentRPC(s.HerdrSocket, "tab.get", map[string]any{"tab_id": s.HerdrTab}, &tab) != nil || tab.Tab.ID != s.HerdrTab {
				return nil, nil
			}
			if (pane.Pane.Label != "" && pane.Pane.Label != all[i].Name && pane.Pane.Label != name) || !herdrTabLabelMatches(tab.Tab.Label, all[i].Name, name) {
				// A name set directly in Herdr locks automatic renaming too.
				all[i].AutoNamePending = false
				all[i].AutoNameSync = false
				return all, nil
			}
			tabName := herdrTabLabel(name)
			if all[i].Name == name && !all[i].AutoNamePending && pane.Pane.Label == name && tab.Tab.Label == tabName {
				return nil, nil
			}
			var result map[string]any
			if err := agentRPC(s.HerdrSocket, "pane.rename", map[string]any{"pane_id": s.HerdrPane, "label": name}, &result); err != nil {
				return nil, err
			}
			if err := agentRPC(s.HerdrSocket, "tab.rename", map[string]any{"tab_id": s.HerdrTab, "label": tabName}, &result); err != nil {
				return nil, err
			}
			if all[i].Name != name {
				all[i].NameRevision++
			}
			all[i].Name = name
			all[i].AutoNamePending = false
			return all, nil
		}
		return nil, nil
	})
}

// An upgrade cannot change observers already loaded by running clients. This
// maintenance entry point applies the same checks without restarting a client.
func refreshAutomaticSessionNames() error {
	var records []session
	if err := withSessions(func(all []session) ([]session, error) { records = append(records, all...); return nil, nil }); err != nil {
		return err
	}
	updated := 0
	for _, s := range records {
		if !s.AutoNameSync && !s.AutoNamePending {
			continue
		}
		captureAutomaticSessionName(s.ID, s.RunToken)
		if next, err := getSession(s.ID); err == nil && next.Name != s.Name && !next.AutoNamePending {
			updated++
		}
	}
	fmt.Printf("Updated %d automatic session names.\n", updated)
	return nil
}
