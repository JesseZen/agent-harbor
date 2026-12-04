package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/ext/fts5"
)

const (
	contentTestConversation = "11111111-1111-4111-8111-111111111111"
	contentTestOther        = "22222222-2222-4222-8222-222222222222"
	contentTestItemsSchema  = `CREATE TABLE thread_items (thread_id TEXT, rollout_ordinal INTEGER, item_json TEXT);`
	contentTestStateSchema  = `CREATE TABLE threads (id TEXT PRIMARY KEY, first_user_message TEXT, title TEXT, preview TEXT);`
)

func contentTestCodex(t *testing.T, h harborService, name string) (sessionView, profileClientHome) {
	t.Helper()
	p := mustProfile(t, h, name)
	b := bindingFor(p)
	return sessionView{session: session{
		ID: name, CLI: "codex", Mode: "local", Profile: &b, CodexHome: p.Clients[0].Home,
		CodexSessionID: contentTestConversation,
	}}, p.Clients[0]
}

func contentTestDB(t *testing.T, path string, agy bool, sql string) {
	t.Helper()
	conn, err := sqlite3.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if agy {
		if err := fts5.Register(conn); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.Exec(sql); err != nil {
		t.Fatal(err)
	}
}

func contentTestWrite(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func contentTestAssert(t *testing.T, snapshot sessionContentSnapshot, id string, want, absent []string) {
	t.Helper()
	entry, ok := snapshot.Entries[id]
	if !ok {
		t.Fatalf("%s has no entry", id)
	}
	for _, word := range want {
		if !strings.Contains(entry.Text, word) {
			t.Errorf("%s missing %q (text length %d, sources %b)", id, word, len(entry.Text), entry.Sources)
		}
	}
	for _, word := range absent {
		if strings.Contains(entry.Text, word) {
			t.Errorf("%s unexpectedly has %q", id, word)
		}
	}
}

func contentTestWALWriter(t *testing.T, path string) func(string) {
	t.Helper()
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 executable required for the independent WAL writer")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	cmd := exec.CommandContext(ctx, bin, "-batch", "-bail", "-init", os.DevNull, path)
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer cancel()
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("SQLite writer: %v", err)
		}
	})
	reader := bufio.NewScanner(out)
	return func(sql string) {
		t.Helper()
		if _, err := io.WriteString(in, sql+"\nSELECT 'harbor-fixture-ready';\n"); err != nil {
			t.Fatal(err)
		}
		for reader.Scan() {
			if reader.Text() == "harbor-fixture-ready" {
				return
			}
		}
		t.Fatalf("SQLite writer stopped before acknowledgement: %v", reader.Err())
	}
}

func TestSessionContentCodexWALAndProfileIsolation(t *testing.T) {
	h, _ := profileFixture(t)
	a, aHome := contentTestCodex(t, h, "A")
	b, bHome := contentTestCodex(t, h, "B")
	path := filepath.Join(aHome.SQLite, "thread_history_1.sqlite")
	state := filepath.Join(aHome.SQLite, "state_5.sqlite")
	write := contentTestWALWriter(t, path)
	write(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;` + contentTestItemsSchema +
		`INSERT INTO thread_items VALUES ('` + contentTestConversation + `', 1, '{"type":"userMessage","content":[{"type":"text","text":"alpha-wal"}]}');`)
	contentTestDB(t, state, false, contentTestStateSchema+
		`INSERT INTO threads VALUES ('`+contentTestConversation+`', 'opening prompt', 'alpha-title', 'alpha-preview');`)
	contentTestDB(t, filepath.Join(bHome.SQLite, "thread_history_1.sqlite"), false, contentTestItemsSchema+
		`INSERT INTO thread_items VALUES ('`+contentTestConversation+`', 1, '{"type":"agentMessage","text":"beta-isolated"}');`)
	contentTestWrite(t, filepath.Join(aHome.Home, "history.jsonl"), fmt.Sprintf("{\"session_id\":%q,\"text\":\"should-not-fallback\"}\n", contentTestConversation))
	all := []sessionView{a, b}
	first := loadSessionContent(context.Background(), all, nil)
	contentTestAssert(t, first, a.ID, []string{"alpha-wal", "opening prompt", "alpha-title", "alpha-preview"}, []string{"beta-isolated", "should-not-fallback"})
	contentTestAssert(t, first, b.ID, []string{"beta-isolated"}, []string{"alpha-wal", "alpha-title"})
	if !first.Stamps[path+"-wal"].Exists || !first.Stamps[path+"-shm"].Exists || !first.Stamps[state].Exists {
		t.Fatalf("missing source stamps: %+v", first.Stamps)
	}
	if _, ok := first.Stamps[filepath.Join(aHome.Home, "history.jsonl")]; ok {
		t.Fatal("unneeded fallback was inspected")
	}
	unchanged := loadSessionContent(context.Background(), all, &first)
	if unchanged.Entries[a.ID] != first.Entries[a.ID] || unchanged.Entries[b.ID] != first.Entries[b.ID] {
		t.Fatal("unchanged entries were not preserved")
	}
	// Preserve the state file stamp to detect accidental rereads during a WAL-only refresh.
	info, err := os.Stat(state)
	if err != nil {
		t.Fatal(err)
	}
	contentTestDB(t, state, false, `UPDATE threads SET title = 'masked-title';`)
	if err := os.Chtimes(state, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if sessionContentStamp(state) != first.Stamps[state] {
		t.Fatal("fixture could not restore the original state file stamp")
	}

	write(`INSERT INTO thread_items VALUES ('` + contentTestConversation + `', 2, '{"type":"agentMessage","text":"new-uncheckpointed"}');
		INSERT INTO thread_items VALUES ('` + contentTestOther + `', 1, '{"type":"agentMessage","text":"different-saved-id"}');`)
	next := loadSessionContent(context.Background(), all, &first)
	if first.Stamps[path] != next.Stamps[path] || first.Stamps[path+"-wal"] == next.Stamps[path+"-wal"] {
		t.Fatalf("expected growth in WAL and unchanged main file: before=%+v after=%+v", first.Stamps, next.Stamps)
	}
	contentTestAssert(t, next, a.ID, []string{"new-uncheckpointed", "alpha-wal", "alpha-title"}, []string{"beta-isolated", "masked-title"})
	contentTestAssert(t, first, a.ID, []string{"alpha-wal"}, []string{"new-uncheckpointed"})
	if next.Entries[b.ID] != first.Entries[b.ID] {
		t.Fatal("unrelated Profile changed")
	}
	all[0].CodexSessionID = contentTestOther
	changed := loadSessionContent(context.Background(), all, &next)
	contentTestAssert(t, changed, a.ID, []string{"different-saved-id"}, []string{"alpha-wal", "new-uncheckpointed", "alpha-title"})
	if changed.Entries[a.ID].Key == next.Entries[a.ID].Key {
		t.Fatal("saved identity did not invalidate the entry")
	}
}

func TestSessionContentCodexFallbackAndRecentBudget(t *testing.T) {
	h, _ := profileFixture(t)
	first, home := contentTestCodex(t, h, "first")
	second := first
	second.ID, second.CodexSessionID = "second", contentTestOther
	path := filepath.Join(home.SQLite, "thread_history_1.sqlite")
	contentTestDB(t, path, false, "CREATE TABLE unrelated (id TEXT);")
	history := filepath.Join(home.Home, "history.jsonl")
	contentTestWrite(t, history, fmt.Sprintf("{\"session_id\":%q,\"text\":\"first-history\"}\n{\"session_id\":%q,\"text\":\"second-history\"}\n",
		contentTestConversation, contentTestOther))
	views := []sessionView{first, second}
	missingTable := loadSessionContent(context.Background(), views, nil)
	contentTestAssert(t, missingTable, first.ID, []string{"first-history"}, []string{"second-history"})
	contentTestAssert(t, missingTable, second.ID, []string{"second-history"}, []string{"first-history"})

	contentTestDB(t, path, false, contentTestItemsSchema)
	empty := loadSessionContent(context.Background(), views, &missingTable)
	contentTestAssert(t, empty, first.ID, []string{"first-history"}, nil)
	contentTestDB(t, filepath.Join(home.SQLite, "state_5.sqlite"), false, contentTestStateSchema+
		`INSERT INTO threads VALUES ('`+contentTestConversation+`', 'Very First Question ' || replace(hex(zeroblob(1024)), '00', '界'), 'Private Title', 'Private Preview');`)
	contentTestDB(t, path, false,
		`INSERT INTO thread_items VALUES ('`+contentTestConversation+`', 1, '{"type":"agentMessage","text":"obsolete-answer"}');
		INSERT INTO thread_items VALUES ('`+contentTestConversation+`', 3, '{"type":"userMessage","content":[{"text":"older block ' || replace(hex(zeroblob(30000)), '00', '猫') || ' recent question"}, {"text":"second recent part"}]}');
		INSERT INTO thread_items VALUES ('`+contentTestConversation+`', 4, '{"type":"agentMessage","text":"recent answer' || printf('%70000s', '') || '"}');
		INSERT INTO thread_items VALUES ('`+contentTestConversation+`', 5, '{"type":"commandExecution","text":"tool-internal"}');
		INSERT INTO thread_items VALUES ('`+contentTestConversation+`', 6, 'broken-json');`)
	full := loadSessionContent(context.Background(), views, &empty)
	contentTestAssert(t, full, first.ID, []string{"very first question", "private title", "private preview", "recent question", "recent answer second recent part"}, []string{"obsolete-answer", "older block", "first-history", "tool-internal"})
	contentTestAssert(t, full, second.ID, []string{"second-history"}, []string{"recent answer"})
	entry := full.Entries[first.ID]
	if !utf8.ValidString(entry.Text) || len(entry.Text) > 64<<10 || len(entry.parts[sessionContentHead].head) > 4<<10 ||
		len(entry.parts[sessionContentBody].body) < (60<<10)-utf8.UTFMax {
		t.Fatalf("incorrect byte budgets: total %d, head %d, body %d", len(entry.Text), len(entry.parts[sessionContentHead].head), len(entry.parts[sessionContentBody].body))
	}
	if !utf8.ValidString(entry.display) || len(entry.display) > 64<<10 ||
		entry.Text != normalizeSessionSearchText(entry.display) ||
		!strings.Contains(entry.display, "Very First Question") || !strings.Contains(entry.display, "Private Title") {
		t.Fatalf("display text failed case or byte budgets: total %d, head %d, body %d",
			len(entry.display), len(entry.parts[sessionContentHead].head), len(entry.parts[sessionContentBody].body))
	}
}

func TestSessionContentStripsANSIBeforeIndexing(t *testing.T) {
	h, _ := profileFixture(t)
	view, home := contentTestCodex(t, h, "Source")
	fallback := view
	fallback.ID, fallback.CodexSessionID = "fallback", contentTestOther
	contentTestDB(t, filepath.Join(home.SQLite, "state_5.sqlite"), false, contentTestStateSchema+
		`INSERT INTO threads VALUES ('`+contentTestConversation+`', 'Ｄｅ' || char(27) || '[31mploy' || char(27) || '[0m', '', '');`)
	contentTestDB(t, filepath.Join(home.SQLite, "thread_history_1.sqlite"), false, contentTestItemsSchema+
		`INSERT INTO thread_items VALUES ('`+contentTestConversation+`', 1, json_object('type','agentMessage','text','Blo' || char(27) || '[32mcked' || char(27) || '[0m'));`)
	line, err := json.Marshal(map[string]string{"session_id": fallback.CodexSessionID, "text": "Arch\x1b[35mived\x1b[0m\t Message"})
	if err != nil {
		t.Fatal(err)
	}
	contentTestWrite(t, filepath.Join(home.Home, "history.jsonl"), string(line)+"\n")
	views := []sessionView{view, fallback}
	snapshot := loadSessionContent(context.Background(), views, nil)
	for id, want := range map[string]string{view.ID: "Deploy Blocked", fallback.ID: "Archived Message"} {
		entry := snapshot.Entries[id]
		if entry.display != want || entry.Text != strings.ToLower(want) {
			t.Fatalf("%s display=%q index=%q", id, entry.display, entry.Text)
		}
	}
	for query, index := range map[string]int{"deploy blocked": 0, "archived message": 1} {
		if hits := rankSessionSearch(views, query, snapshot.Entries); !slices.Equal(hits, []sessionSearchHit{{index, 0, sessionSearchContent}}) {
			t.Fatalf("%q should match across SGR boundaries: %+v", query, hits)
		}
	}
	if hits := rankSessionSearch(views, "31m", snapshot.Entries); len(hits) != 0 {
		t.Fatalf("SGR parameters were indexed: %+v", hits)
	}
	for _, keepEnd := range []bool{false, true} {
		display, search := limitSessionContent(strings.Repeat("İ", 24), 24, keepEnd)
		if display != strings.Repeat("İ", 8) || search != normalizeSessionSearchText(display) || len(search) != 24 {
			t.Fatalf("source and folded text diverged at the byte limit: display=%q index=%q", display, search)
		}
	}
}

func TestSessionContentLegacyCodexUsesOnlyVerifiedHistory(t *testing.T) {
	_, root := profileFixture(t)
	home := filepath.Join(root, "codex")
	sqliteHome := filepath.Join(root, "other-sqlite")
	for _, dir := range []string{home, sqliteHome} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_HOME", home)
	t.Setenv("CODEX_SQLITE_HOME", sqliteHome)
	history := filepath.Join(home, "history.jsonl")
	contentTestWrite(t, history, fmt.Sprintf("{\"session_id\":%q,\"text\":\"legacy prompt\"}\n", contentTestConversation))
	contentTestDB(t, filepath.Join(sqliteHome, "thread_history_1.sqlite"), false, contentTestItemsSchema+
		`INSERT INTO thread_items VALUES ('`+contentTestConversation+`', 1, '{"type":"agentMessage","text":"other SQLite body"}');`)
	contentTestDB(t, filepath.Join(sqliteHome, "state_5.sqlite"), false, contentTestStateSchema+
		`INSERT INTO threads VALUES ('`+contentTestConversation+`', 'other SQLite first question', '', '');`)
	views := []sessionView{{session: session{ID: "legacy", CLI: "codex", CodexHome: home, CodexSessionID: contentTestConversation}}}
	snapshot := loadSessionContent(context.Background(), views, nil)
	contentTestAssert(t, snapshot, "legacy", []string{"legacy prompt"}, []string{"other sqlite"})
	if _, ok := snapshot.Stamps[history]; !ok || len(snapshot.Stamps) != 1 {
		t.Fatalf("legacy record did not restrict source stamps to history: %+v", snapshot.Stamps)
	}
}

func TestSessionContentRetriesUnreadableHistory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("file permission denial requires an unprivileged user")
	}
	h, _ := profileFixture(t)
	view, home := contentTestCodex(t, h, "retry")
	path := filepath.Join(home.Home, "history.jsonl")
	contentTestWrite(t, path, fmt.Sprintf("{\"session_id\":%q,\"text\":\"retried prompt\"}\n", contentTestConversation))
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	views := []sessionView{view}
	denied := loadSessionContent(context.Background(), views, nil)
	entry, ok := denied.Entries[view.ID]
	if !ok || entry.Text != "" || !entry.parts[sessionContentFallback].retry || !denied.Stamps[path].Exists {
		t.Fatalf("unreadable history was not marked for retry: %+v", entry)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	recovered := loadSessionContent(context.Background(), views, &denied)
	if denied.Stamps[path] != recovered.Stamps[path] {
		t.Fatal("permission change altered the cache stamp")
	}
	contentTestAssert(t, recovered, view.ID, []string{"retried prompt"}, nil)
}

func TestSessionContentAGYFTSAndTranscriptFallback(t *testing.T) {
	h, root := profileFixture(t)
	t.Setenv("HOME", root)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	p, err := h.ensureAGYProfile()
	if err != nil {
		t.Fatal(err)
	}
	b, err := bindingOf(p, agyClient)
	if err != nil {
		t.Fatal(err)
	}
	e, err := h.ResolveProfileClient(profileClientRequest{b})
	if err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(e.Home, "brain", contentTestConversation, ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0700); err != nil {
		t.Fatal(err)
	}
	projectIdentity, err := observedDirectoryIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	historyIdentity, err := profileDirectory(e.Home, false)
	if err != nil {
		t.Fatal(err)
	}
	views := []sessionView{{session: session{
		ID: "agy", Version: 3, CLI: agyClient, Mode: "local", WorkingDirectory: root, Profile: &b,
		AGYEnvironment: &agySessionEnvironment{ProjectIdentity: projectIdentity, HistoryIdentity: historyIdentity},
		Conversation:   &conversationEvidence{Reference: herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: contentTestConversation}},
	}}}
	transcript := filepath.Join(logs, "transcript.jsonl")
	contentTestWrite(t, transcript, `{"type":"USER_INPUT","content":"fallback user"}
{"type":"OTHER","content":"ignored event"}
{"type":"PLANNER_RESPONSE","content":"fallback agent"}
{"type":"PLANNER_RESPONSE","content":["ignored nonstring"]}
`)
	path := filepath.Join(e.Home, "conversation_summaries.db")
	contentTestDB(t, path, false, `CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, title TEXT, preview TEXT);
		INSERT INTO conversation_summaries VALUES ('`+contentTestConversation+`', 'summary title', 'summary preview');`)
	fallback := loadSessionContent(context.Background(), views, nil)
	contentTestAssert(t, fallback, "agy", []string{"summary preview", "summary title", "fallback user", "fallback agent"}, []string{"ignored event", "ignored nonstring"})
	if got := fallback.Entries["agy"].Sources; got != 1<<sessionContentHead|1<<sessionContentFallback {
		t.Fatalf("missing FTS should retain summary and transcript sources, got %b", got)
	}

	contentTestDB(t, path, true, `CREATE VIRTUAL TABLE conversations_fts USING fts5(
		conversation_id UNINDEXED, chunk_index UNINDEXED, title, user_body, agent_body, tokenize='unicode61 remove_diacritics 2');
		INSERT INTO conversations_fts VALUES ('`+contentTestConversation+`', -1, 'fts title', '', '');`)
	titleOnly := loadSessionContent(context.Background(), views, &fallback)
	contentTestAssert(t, titleOnly, "agy", []string{"fts title", "fallback user"}, nil)

	contentTestDB(t, path, true, `INSERT INTO conversations_fts VALUES ('`+contentTestConversation+`', 1, '', 'fts user', 'fts agent');
		INSERT INTO conversations_fts VALUES ('`+contentTestOther+`', 1, 'other title', 'other user', 'other agent');`)
	fts := loadSessionContent(context.Background(), views, &titleOnly)
	contentTestAssert(t, fts, "agy", []string{"summary title", "fts title", "fts user", "fts agent"}, []string{"fallback user", "fallback agent", "other user"})
	if _, read := fts.Stamps[transcript]; read {
		t.Fatal("transcript consulted after FTS provided body")
	}
	views[0].AGYEnvironment = &agySessionEnvironment{ProjectIdentity: projectIdentity, HistoryIdentity: "replaced"}
	if next := loadSessionContent(context.Background(), views, &fts); len(next.Entries) != 0 {
		t.Fatal("changed AGY history root reused an entry")
	}
}

func TestSessionContentClaudeHistoryAndJSONLBoundaries(t *testing.T) {
	f := newClaudeStageFixture(t)
	s := f.createSession(t)
	s.Version = 3
	s.Conversation = &conversationEvidence{Reference: herdrIdentity{Source: claudeIdentitySource, Agent: claudeClient, Kind: "id", Value: contentTestConversation}}
	row := func(id, project, display string) string {
		return fmt.Sprintf("{\"sessionId\":%q,\"project\":%q,\"display\":%q}\n", id, project, display)
	}
	file := filepath.Join(f.config, "history.jsonl")
	old := row(contentTestConversation, f.project, "outside bounded tail")
	truncated := row(contentTestConversation, f.project, "truncated first line")
	long := row(contentTestConversation, f.project, "too long "+strings.Repeat("x", sessionContentLineBytes))
	correct := row(contentTestConversation, f.project+"/../project", "ＣＬＡＵＤＥ 最新 Thread_ID")
	tail := long + "{malformed}\n" + correct +
		row(contentTestConversation, f.root, "wrong project") + row(contentTestOther, f.project, "wrong id") +
		strings.TrimSuffix(row(contentTestConversation, f.project, "unfinished last line"), "\n")
	fill := strings.Repeat(" ", sessionContentTailBytes-len(truncated)-len(tail)-1) + "\n"
	contentTestWrite(t, file, old+"truncated-prefix "+truncated+fill+tail)

	views := []sessionView{{session: s}}
	snapshot := loadSessionContent(context.Background(), views, nil)
	contentTestAssert(t, snapshot, s.ID, []string{"claude 最新 thread_id"},
		[]string{"outside bounded tail", "truncated first line", "too long", "malformed", "wrong project", "wrong id", "unfinished last line"})
}

func TestSessionContentJSONLTailStartsOnLineBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	first := "{\"text\":\"first complete row\"}\n"
	last := "{\"text\":\"last row\"}\n"
	fill := strings.Repeat(" ", sessionContentTailBytes-len(first)-len(last)-1) + "\n"
	contentTestWrite(t, path, "{\"text\":\"outside tail\"}\n"+first+fill+last)
	var lines []string
	if err := readSessionContentJSONL(context.Background(), path, func(line []byte) {
		lines = append(lines, string(line))
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lines, []string{first, last}) {
		t.Fatalf("aligned tail yielded %q", lines)
	}
}

func TestSessionContentSearchFuzzyRanking(t *testing.T) {
	views := []sessionView{
		{session: session{ID: "body"}},
		{session: session{ID: "weak", Name: "zz sub category search additional notes"}},
		{session: session{ID: "strong", Name: "SessionContentSearch"}},
		{session: session{ID: "tie", Name: "SessionContentSearch"}},
		{session: session{ID: "another-mixed", Name: "SessionContentSearch"}},
	}
	entries := map[string]sessionContentEntry{
		"body":          {Text: "scs wal"},
		"strong":        {Text: "sqlite wal"},
		"another-mixed": {Text: "wal update"},
	}
	want := []sessionSearchHit{{2, 0, sessionSearchMetadata}, {3, 1, sessionSearchMetadata}, {4, 2, sessionSearchMetadata},
		{1, 3, sessionSearchMetadata}, {0, 4, sessionSearchContent}}
	if got := rankSessionSearch(views, "scs", entries); !slices.Equal(got, want) {
		t.Errorf("abbreviation, score order, and stable ties: got %+v, want %+v", got, want)
	}
	want = []sessionSearchHit{{0, 0, sessionSearchContent}, {2, 1, sessionSearchContent}, {4, 2, sessionSearchContent}}
	if got := rankSessionSearch(views, "scs ＷＡＬ", entries); !slices.Equal(got, want) {
		t.Errorf("fuzzy metadata and content AND: got %+v, want %+v", got, want)
	}
	if got := rankSessionSearch(views, "scs missing", entries); len(got) != 0 {
		t.Errorf("unexpected AND match: %+v", got)
	}
}

func TestSessionContentSearchUnicodeAND(t *testing.T) {
	views := []sessionView{
		{session: session{ID: "body"}},
		{session: session{ID: "mixed", Name: "Thread_ID"}},
		{session: session{ID: "meta", Name: "ｔｈｒｅａｄ＿ｉｄ", Role: "评审"}},
		{session: session{ID: "partial", Name: "Thread_ID"}},
	}
	entries := map[string]sessionContentEntry{
		"body":  {Text: normalizeSessionSearchText("评审 Ｔｈｒｅａｄ＿ＩＤ Straße 跨界")},
		"mixed": {Text: "评审"},
	}
	want := []sessionSearchHit{{2, 0, sessionSearchMetadata}, {0, 1, sessionSearchContent}, {1, 2, sessionSearchContent}}
	for _, query := range []string{"THREAD_ID 评", "ＴＨＲＥＡＤ＿ＩＤ  评审"} {
		if got := rankSessionSearch(views, query, entries); !slices.Equal(got, want) {
			t.Errorf("%q: got %+v, want %+v", query, got, want)
		}
	}
	if got := rankSessionSearch(views, "straße 跨界", entries); !slices.Equal(got, []sessionSearchHit{{0, 0, sessionSearchContent}}) {
		t.Errorf("Unicode case folding and AND: %+v", got)
	}
	for i, hit := range rankSessionSearch(views, " \t\u3000", entries) {
		if hit.Index != i {
			t.Fatalf("blank query reordered views: %+v", hit)
		}
	}
}
