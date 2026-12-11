package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/ext/fts5"
	"github.com/sahilm/fuzzy"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	sessionContentHeadBytes = 4 << 10
	sessionContentBodyBytes = 60 << 10
	sessionContentTailBytes = 4 << 20
	sessionContentLineBytes = 256 << 10
	sessionContentTimeout   = 750 * time.Millisecond
)

type fileStamp struct {
	Exists        bool
	Dev, Ino      uint64
	Size, MtimeNS int64
}

type sessionContentSnapshot struct {
	Entries map[string]sessionContentEntry
	Stamps  map[string]fileStamp
}

type sessionContentReader interface {
	ReadSessionContent(context.Context, []sessionView, *sessionContentSnapshot) sessionContentSnapshot
}

func (harborService) ReadSessionContent(ctx context.Context, views []sessionView, previous *sessionContentSnapshot) sessionContentSnapshot {
	return loadSessionContent(ctx, views, previous)
}

// A list refresh may finish while the reader is still working on an older list.
// Install only entries whose recorded history binding still matches.
func (s *sessionContentSnapshot) forViews(views []sessionView) *sessionContentSnapshot {
	if s == nil || len(s.Entries) == 0 {
		return s
	}
	entries := make(map[string]sessionContentEntry, min(len(views), len(s.Entries)))
	for _, view := range views {
		if entry, ok := s.Entries[view.ID]; ok && !view.External && entry.binding == sessionContentBindingFor(view) {
			entries[view.ID] = entry
		}
	}
	if len(entries) == len(s.Entries) {
		return s
	}
	return &sessionContentSnapshot{Entries: entries, Stamps: s.Stamps}
}

// Cached search hits and preview snippets key on snapshot identity. A reader
// still probes files on every refresh. Reuse identity only for the exact
// filtered result, including file stamps, bindings and retry state.
func (s *sessionContentSnapshot) reuseEqual(previous *sessionContentSnapshot) *sessionContentSnapshot {
	if s != nil && previous != nil && maps.Equal(s.Stamps, previous.Stamps) && maps.Equal(s.Entries, previous.Entries) {
		return previous
	}
	return s
}

type sessionContentEntry struct {
	Key     string
	Text    string // Case-folded display, with identical boundaries for head and body.
	Sources uint8
	display string
	binding sessionContentBinding
	parts   [sessionContentSlotCount]sessionContentPart
}

type sessionContentPart struct {
	head, body string
	retry      bool
}

// The record evidence that determines which history a snapshot can describe.
// Runtime, name, pin and archive changes do not change its ownership.
type sessionContentBinding struct {
	cli, mode, project, codexHome, codexID string
	profile                                profileBinding
	reference                              herdrIdentity
	version                                int
	bound, neutral, external               bool
	historyPath, historyID, projectID      string
}

func sessionContentBindingFor(v sessionView) sessionContentBinding {
	b := sessionContentBinding{cli: v.CLI, mode: v.Mode, codexHome: v.CodexHome, codexID: v.CodexSessionID, external: v.External}
	if v.Profile != nil {
		b.profile, b.bound = *v.Profile, true
	}
	if v.Conversation != nil {
		b.reference, b.version, b.neutral = v.Conversation.Reference, v.Version, true
	}
	switch v.CLI {
	case agyClient:
		b.project = v.WorkingDirectory
		if env := v.AGYEnvironment; env != nil {
			b.historyID, b.projectID = env.HistoryIdentity, env.ProjectIdentity
		}
	case claudeClient:
		b.project = v.WorkingDirectory
		if env := v.ClaudeEnvironment; env != nil {
			b.historyPath, b.historyID, b.projectID = env.ConfigDir, env.ConfigIdentity, env.ProjectIdentity
		}
	}
	return b
}

const (
	sessionContentHead = iota
	sessionContentBody
	sessionContentFallback
	sessionContentSlotCount
)

type sessionContentFormat uint8

const (
	contentCodexState sessionContentFormat = iota
	contentCodexItems
	contentAGYSummary
	contentAGYFTS
	contentCodexHistory
	contentAGYTranscript
	contentClaudeHistory
)

type sessionContentSource struct {
	path   string
	format sessionContentFormat
}

type sessionContentRow struct {
	id, project string
}

type sessionContentCandidate struct {
	harborID string
	row      sessionContentRow
	sources  [sessionContentSlotCount]sessionContentSource
	entry    sessionContentEntry
}

func sessionContentCandidateFor(v sessionView) (sessionContentCandidate, bool) {
	s := v.session
	id := sessionConversationID(s)
	if v.External || id == "" {
		return sessionContentCandidate{}, false
	}
	if s.Conversation != nil {
		ref := s.Conversation.Reference
		if ref.Kind != "id" || !validClientReference(s.CLI, ref) || neutralReferenceCheck(s) != nil {
			return sessionContentCandidate{}, false
		}
	} else if s.CLI != "codex" {
		return sessionContentCandidate{}, false
	}
	switch s.CLI {
	case "codex":
		if !validCodexID(id) {
			return sessionContentCandidate{}, false
		}
	case agyClient, claudeClient:
	default:
		return sessionContentCandidate{}, false
	}
	e, err := sessionClientEnvironment(s)
	if err != nil {
		return sessionContentCandidate{}, false
	}
	c := sessionContentCandidate{harborID: s.ID, row: sessionContentRow{id: id}}
	switch s.CLI {
	case "codex":
		home := environmentValue(e.Environment, "CODEX_HOME")
		if home == "" {
			home = filepath.Join(environmentValue(e.Environment, "HOME"), ".codex")
		}
		if !filepath.IsAbs(home) ||
			s.CodexHome != "" && filepath.Clean(home) != s.CodexHome ||
			s.Profile == nil && s.CodexHome == "" {
			return sessionContentCandidate{}, false
		}
		if s.Profile != nil {
			c.sources[sessionContentHead] = sessionContentSource{filepath.Join(e.SQLite, "state_5.sqlite"), contentCodexState}
			c.sources[sessionContentBody] = sessionContentSource{filepath.Join(e.SQLite, "thread_history_1.sqlite"), contentCodexItems}
		}
		c.sources[sessionContentFallback] = sessionContentSource{filepath.Join(home, "history.jsonl"), contentCodexHistory}
	case agyClient:
		if s.AGYEnvironment == nil || s.Mode != "local" || e.Kind != profileExisting {
			return sessionContentCandidate{}, false
		}
		project, projectErr := observedDirectoryIdentity(s.WorkingDirectory)
		history, historyErr := profileDirectory(e.Home, false)
		if projectErr != nil || historyErr != nil ||
			!directoryIdentityMatches(s.AGYEnvironment.ProjectIdentity, project) ||
			!directoryIdentityMatches(s.AGYEnvironment.HistoryIdentity, history) {
			return sessionContentCandidate{}, false
		}
		path := filepath.Join(e.Home, "conversation_summaries.db")
		c.sources[sessionContentHead] = sessionContentSource{path, contentAGYSummary}
		c.sources[sessionContentBody] = sessionContentSource{path, contentAGYFTS}
		if claudeUUID.MatchString(id) {
			path := filepath.Join(e.Home, "brain", id, ".system_generated", "logs", "transcript.jsonl")
			c.sources[sessionContentFallback] = sessionContentSource{path, contentAGYTranscript}
		}
	case claudeClient:
		if checkClaudeDirectories(s, e) != nil {
			return sessionContentCandidate{}, false
		}
		c.row.project = normalizeFilterDirectory(s.WorkingDirectory)
		c.sources[sessionContentFallback] = sessionContentSource{filepath.Join(e.Home, "history.jsonl"), contentClaudeHistory}
	}
	c.entry.Key = strings.Join([]string{s.CLI, profileBindingText(s.Profile), id, c.row.project,
		c.sources[sessionContentHead].path, c.sources[sessionContentBody].path, c.sources[sessionContentFallback].path}, "\x00")
	c.entry.binding = sessionContentBindingFor(v)
	return c, true
}

func sessionContentStamp(path string) fileStamp {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fileStamp{}
	}
	stat := info.Sys().(*syscall.Stat_t)
	return fileStamp{true, uint64(stat.Dev), uint64(stat.Ino), info.Size(), info.ModTime().UnixNano()}
}

type sessionContentJob struct {
	row  sessionContentRow
	part *sessionContentPart
}

func loadSessionContent(ctx context.Context, views []sessionView, previous *sessionContentSnapshot) sessionContentSnapshot {
	if previous == nil {
		previous = &sessionContentSnapshot{}
	}
	next := sessionContentSnapshot{Entries: make(map[string]sessionContentEntry), Stamps: make(map[string]fileStamp)}
	var candidates []sessionContentCandidate
	for _, v := range views {
		if ctx.Err() != nil {
			break
		}
		if c, ok := sessionContentCandidateFor(v); ok {
			candidates = append(candidates, c)
		}
	}
	stamp := func(path string) fileStamp {
		if value, ok := next.Stamps[path]; ok {
			return value
		}
		value := sessionContentStamp(path)
		next.Stamps[path] = value
		return value
	}
	queue := func(batches map[string]map[sessionContentFormat][]sessionContentJob, c *sessionContentCandidate, slot int) {
		source := c.sources[slot]
		if source.path == "" {
			return
		}
		main := stamp(source.path)
		old := previous.Entries[c.harborID]
		reuse := old.Key == c.entry.Key && !old.parts[slot].retry && previous.Stamps[source.path] == main
		if slot != sessionContentFallback {
			for _, suffix := range []string{"-wal", "-shm"} {
				sidecar := stamp(source.path + suffix)
				reuse = reuse && previous.Stamps[source.path+suffix] == sidecar
			}
		} else if old.parts[sessionContentBody].body != "" {
			reuse = false
		}
		if reuse {
			c.entry.parts[slot] = old.parts[slot]
		} else if main.Exists {
			byFormat := batches[source.path]
			if byFormat == nil {
				byFormat = make(map[sessionContentFormat][]sessionContentJob)
				batches[source.path] = byFormat
			}
			byFormat[source.format] = append(byFormat[source.format], sessionContentJob{c.row, &c.entry.parts[slot]})
		}
	}

	dbs := make(map[string]map[sessionContentFormat][]sessionContentJob)
	for i := range candidates {
		queue(dbs, &candidates[i], sessionContentHead)
		queue(dbs, &candidates[i], sessionContentBody)
	}
	for path, batches := range dbs {
		readSessionContentDB(ctx, path, batches)
	}

	jsonBatches := make(map[string]map[sessionContentFormat][]sessionContentJob)
	for i := range candidates {
		c := &candidates[i]
		if c.entry.parts[sessionContentBody].body == "" {
			queue(jsonBatches, c, sessionContentFallback)
		}
	}
	for path, batches := range jsonBatches {
		for format, jobs := range batches {
			readSessionContentHistory(ctx, sessionContentSource{path, format}, jobs)
		}
	}

	for i := range candidates {
		c := &candidates[i]
		old := previous.Entries[c.harborID]
		entry := c.entry
		if old.Key == entry.Key && old.binding == entry.binding && old.parts == entry.parts {
			next.Entries[c.harborID] = old
			continue
		}
		head := entry.parts[sessionContentHead].head
		primary := entry.parts[sessionContentBody]
		fallback := entry.parts[sessionContentFallback].body
		if head != "" {
			entry.Sources |= 1 << sessionContentHead
		}
		if primary.head != "" || primary.body != "" {
			entry.Sources |= 1 << sessionContentBody
		}
		if fallback != "" {
			entry.Sources |= 1 << sessionContentFallback
		}
		// Leave room for the separator between the reserved head and the body.
		displayHead, searchHead := limitSessionContent(joinContent(head, primary.head), sessionContentHeadBytes-1, false)
		displayBody, searchBody := limitSessionContent(joinContent(primary.body, fallback), sessionContentBodyBytes, true)
		entry.display = joinContent(displayHead, displayBody)
		entry.Text = joinContent(searchHead, searchBody)
		next.Entries[c.harborID] = entry
	}
	return next
}

func readSessionContentDB(ctx context.Context, path string, batches map[sessionContentFormat][]sessionContentJob) {
	ctx, cancel := context.WithTimeout(ctx, sessionContentTimeout)
	defer cancel()
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	conn, err := sqlite3.OpenContext(ctx, uri.String())
	if err != nil {
		for _, jobs := range batches {
			markSessionContentDBRetry(jobs, err)
		}
		return
	}
	defer conn.Close()
	conn.SetInterrupt(ctx)
	if err := conn.BusyTimeout(150 * time.Millisecond); err != nil {
		return
	}
	var ftsErr error
	if len(batches[contentAGYSummary])+len(batches[contentAGYFTS]) > 0 {
		ftsErr = fts5.Register(conn)
	}
	for _, format := range []sessionContentFormat{contentCodexState, contentCodexItems, contentAGYSummary, contentAGYFTS} {
		jobs := batches[format]
		if len(jobs) == 0 {
			continue
		}
		if format == contentAGYFTS && ftsErr != nil {
			markSessionContentDBRetry(jobs, ftsErr)
			continue
		}
		markSessionContentDBRetry(jobs, querySessionContentDB(conn, format, jobs))
	}
}

func markSessionContentDBRetry(jobs []sessionContentJob, err error) {
	if errors.Is(err, sqlite3.BUSY) || errors.Is(err, sqlite3.LOCKED) || errors.Is(err, sqlite3.INTERRUPT) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		markSessionContentRetry(jobs)
	}
}

func markSessionContentRetry(jobs []sessionContentJob) {
	for _, job := range jobs {
		job.part.retry = true
	}
}

func querySessionContentDB(conn *sqlite3.Conn, format sessionContentFormat, jobs []sessionContentJob) error {
	var query string
	switch format {
	case contentCodexState:
		query = `SELECT id, substr(first_user_message, 1, 4096), substr(title, 1, 4096), substr(preview, 1, 4096)
			FROM threads WHERE id COLLATE BINARY IN (SELECT value FROM json_each(?))`
	case contentCodexItems:
		query = `SELECT thread_id,
			substr(CASE WHEN piece.type = 'object' THEN
				CASE WHEN json_type(piece.value, '$.text') = 'text' THEN piece.value ->> '$.text' END
			END, -131072)
			FROM thread_items
			JOIN json_each(CASE WHEN json_valid(item_json) THEN
				CASE item_json ->> '$.type'
					WHEN 'userMessage' THEN item_json -> '$.content'
					WHEN 'agentMessage' THEN json_array(json_object('text', item_json ->> '$.text'))
				END
			END) AS piece
			WHERE thread_id COLLATE BINARY IN (SELECT value FROM json_each(?))
			ORDER BY thread_id DESC, rollout_ordinal DESC, CAST(piece.key AS INTEGER) DESC`
	case contentAGYSummary:
		query = `SELECT conversation_id, substr(title, 1, 3072), substr(preview, 1, 3072)
			FROM conversation_summaries WHERE conversation_id COLLATE BINARY IN (SELECT value FROM json_each(?))`
	case contentAGYFTS:
		query = `SELECT conversation_id, substr(title, 1, 1024), substr(user_body, -61440), substr(agent_body, -61440)
			FROM conversations_fts WHERE conversation_id COLLATE BINARY IN (SELECT value FROM json_each(?))
			ORDER BY CAST(chunk_index AS INTEGER) = -1 DESC, CAST(chunk_index AS INTEGER) DESC`
	}

	type result struct {
		head       string
		body       strings.Builder
		foldedSize int
		full       bool
	}
	appendBody := func(r *result, raw string) bool {
		return appendRecentContent(&r.body, &r.foldedSize, normalizeSessionDisplayText(raw))
	}
	columnHead := func(raw string, size int) string {
		head, _ := limitSessionContent(normalizeSessionDisplayText(raw), size, false)
		return head
	}
	rows := make(map[string]*result)
	ids := make([]string, 0, len(jobs))
	for _, job := range jobs {
		if _, seen := rows[job.row.id]; !seen {
			rows[job.row.id] = &result{}
			ids = append(ids, job.row.id)
		}
	}
	args, _ := json.Marshal(ids)
	stmt, _, err := conn.Prepare(query)
	if err != nil {
		return err
	}
	defer stmt.Close()
	if err := stmt.BindText(1, string(args)); err != nil {
		return err
	}

	fullCount := 0
	for fullCount < len(rows) && stmt.Step() {
		r := rows[stmt.ColumnText(0)]
		if r.full {
			continue
		}
		switch format {
		case contentCodexState:
			first := columnHead(stmt.ColumnText(1), 2<<10)
			title := columnHead(stmt.ColumnText(2), 1<<10)
			preview := normalizeSessionDisplayText(stmt.ColumnText(3))
			r.head, _ = limitSessionContent(joinContent(joinContent(first, title), preview), sessionContentHeadBytes-1, false)
			r.full = true
		case contentCodexItems:
			r.full = appendBody(r, stmt.ColumnText(1))
		case contentAGYSummary:
			title := columnHead(stmt.ColumnText(1), 1<<10)
			r.head, _ = limitSessionContent(joinContent(title, normalizeSessionDisplayText(stmt.ColumnText(2))), 3<<10, false)
			r.full = true
		case contentAGYFTS:
			if r.head == "" {
				r.head = columnHead(stmt.ColumnText(1), 1<<10)
			}
			r.full = appendBody(r, stmt.ColumnText(3)) || appendBody(r, stmt.ColumnText(2))
		}
		if r.full {
			fullCount++
		}
	}
	if err := stmt.Err(); err != nil {
		return err
	}
	for _, job := range jobs {
		r := rows[job.row.id]
		*job.part = sessionContentPart{head: r.head, body: r.body.String()}
	}
	return nil
}

func readSessionContentHistory(ctx context.Context, source sessionContentSource, jobs []sessionContentJob) {
	ctx, cancel := context.WithTimeout(ctx, sessionContentTimeout)
	defer cancel()
	if source.format == contentAGYTranscript {
		resolved, err := filepath.EvalSymlinks(source.path)
		if err != nil {
			markSessionContentRetry(jobs)
			return
		}
		if resolved != source.path {
			return
		}
	}

	rows := make(map[string]map[string][]byte)
	for _, job := range jobs {
		projects := rows[job.row.id]
		if projects == nil {
			projects = make(map[string][]byte)
			rows[job.row.id] = projects
		}
		projects[job.row.project] = nil
	}
	projectPaths := make(map[string]string)
	err := readSessionContentJSONL(ctx, source.path, func(line []byte) {
		var record struct {
			CodexID  string `json:"session_id"`
			ClaudeID string `json:"sessionId"`
			Project  string `json:"project"`
			Text     string `json:"text"`
			Display  string `json:"display"`
			Type     string `json:"type"`
			Content  string `json:"content"`
		}
		if json.Unmarshal(line, &record) != nil {
			return
		}
		var row sessionContentRow
		var text string
		switch source.format {
		case contentCodexHistory:
			row.id, text = record.CodexID, record.Text
		case contentClaudeHistory:
			if rows[record.ClaudeID] == nil || !filepath.IsAbs(record.Project) {
				return
			}
			project, found := projectPaths[record.Project]
			if !found {
				project = normalizeFilterDirectory(record.Project)
				projectPaths[record.Project] = project
			}
			row = sessionContentRow{record.ClaudeID, project}
			text = record.Display
		case contentAGYTranscript:
			if record.Type != "USER_INPUT" && record.Type != "PLANNER_RESPONSE" {
				return
			}
			row, text = jobs[0].row, record.Content
		}
		projects := rows[row.id]
		data, wanted := projects[row.project]
		if !wanted {
			return
		}
		projects[row.project] = appendHistoryContent(data, normalizeSessionDisplayText(text))
	})
	if err != nil {
		markSessionContentRetry(jobs)
		return
	}
	for _, job := range jobs {
		job.part.body, _ = limitSessionContent(string(rows[job.row.id][job.row.project]), sessionContentBodyBytes, true)
	}
}

func appendHistoryContent(data []byte, text string) []byte {
	text = contentSuffix(text, sessionContentBodyBytes)
	if text == "" {
		return data
	}
	if len(data) > 0 {
		data = append(data, ' ')
	}
	data = append(data, text...)
	if len(data) > 2*sessionContentBodyBytes {
		start := len(data) - sessionContentBodyBytes
		for !utf8.RuneStart(data[start]) {
			start++
		}
		data = data[:copy(data, data[start:])]
	}
	return data
}

func readSessionContentJSONL(ctx context.Context, path string, visit func([]byte)) error {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	start := max(0, info.Size()-sessionContentTailBytes)
	var discard bool
	if start > 0 {
		var previous [1]byte
		if _, err := file.ReadAt(previous[:], start-1); err != nil {
			return err
		}
		discard = previous[0] != '\n'
	}
	reader := bufio.NewReaderSize(io.NewSectionReader(file, start, info.Size()-start), sessionContentLineBytes)
	for ctx.Err() == nil {
		line, err := reader.ReadSlice('\n')
		switch err {
		case bufio.ErrBufferFull:
			discard = true
		case nil:
			if !discard {
				visit(line)
			}
			discard = false
		case io.EOF:
			return nil
		default:
			return err
		}
	}
	return ctx.Err()
}

func normalizeSessionSearchText(text string) string {
	return cases.Fold().String(normalizeSessionDisplayText(text))
}

func normalizeSessionDisplayText(text string) string {
	return strings.Join(strings.Fields(norm.NFKC.String(cleanUI(strings.ToValidUTF8(text, "�")))), " ")
}

// Keep the searchable and displayed text on the same rune boundaries, even
// when case folding expands a rune and reaches the byte budget first.
func limitSessionContent(text string, size int, keepEnd bool) (string, string) {
	if keepEnd {
		text = contentSuffix(text, size)
	} else {
		text = contentPrefix(text, size)
	}
	fold := cases.Fold()
	search := fold.String(text)
	if len(search) <= size {
		return text, search
	}
	for excess := len(search) - size; excess > 0; {
		var r rune
		var n int
		if keepEnd {
			r, n = utf8.DecodeRuneInString(text)
			text = text[n:]
		} else {
			r, n = utf8.DecodeLastRuneInString(text)
			text = text[:len(text)-n]
		}
		excess -= len(fold.String(string(r)))
	}
	text = strings.TrimSpace(text)
	return text, fold.String(text)
}

func contentPrefix(text string, size int) string {
	if len(text) <= size {
		return text
	}
	for !utf8.RuneStart(text[size]) {
		size--
	}
	return strings.TrimSpace(text[:size])
}

func contentSuffix(text string, size int) string {
	if len(text) <= size {
		return text
	}
	start := len(text) - size
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return strings.TrimSpace(text[start:])
}

func joinContent(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + " " + b
}

// Reports whether the body budget is full.
func appendRecentContent(body *strings.Builder, foldedSize *int, text string) bool {
	left := sessionContentBodyBytes - max(body.Len(), *foldedSize)
	if left < utf8.UTFMax {
		return false
	}
	if text == "" {
		return false
	}
	if body.Len() > 0 {
		left--
	}
	text, search := limitSessionContent(text, left, true)
	if text != "" {
		if body.Len() > 0 {
			body.WriteByte(' ')
			*foldedSize += 1
		}
		body.WriteString(text)
		*foldedSize += len(search)
	}
	return sessionContentBodyBytes-max(body.Len(), *foldedSize) < utf8.UTFMax
}

func sessionContentSnippet(entry sessionContentEntry, query string, maxWidth int, preferredTerms ...string) (string, map[int]bool) {
	if entry.display == "" || maxWidth <= 0 {
		return "", nil
	}
	terms := strings.Fields(normalizeSessionSearchText(query))
	fold := cases.Fold()
	value := entry.Text
	findAnchor := func(anchors []string) (first, last int) {
		first = len(value)
		for _, term := range anchors {
			if at := strings.Index(value, term); at >= 0 && at <= first {
				if at < first {
					last = 0
				}
				first, last = at, max(last, at+len(term))
			}
		}
		return first, last
	}
	first, last := findAnchor(preferredTerms)
	if last == 0 {
		first, last = findAnchor(terms)
	}
	if last == 0 {
		return "", nil
	}

	// Carry folded byte offsets alongside display grapheme boundaries. A fold
	// can expand a single displayed rune (for example ß to ss).
	type boundary struct{ offset, folded, cells int }
	bounds := make([]boundary, 1, min(len(entry.display)+1, 128))
	anchorCells := 0
	for rest := entry.display; rest != ""; {
		cluster, cells := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
		n := len(cluster)
		folded := n
		if n > 1 {
			folded = len(fold.String(cluster))
		}
		prev := bounds[len(bounds)-1]
		next := boundary{prev.offset + n, prev.folded + folded, prev.cells + cells}
		bounds = append(bounds, next)
		if prev.folded <= first && first < next.folded {
			anchorCells = prev.cells
		}
		if next.folded >= last && next.cells-anchorCells > maxWidth {
			break
		}
		rest = rest[n:]
	}
	anchor := sort.Search(len(bounds), func(i int) bool { return bounds[i].folded > first }) - 1
	matchEnd := sort.Search(len(bounds), func(i int) bool { return bounds[i].folded >= last })
	total := bounds[len(bounds)-1].cells
	start, end := 0, len(bounds)-1
	if total > maxWidth {
		context := min(maxWidth/3, max(0, maxWidth-2-(bounds[matchEnd].cells-bounds[anchor].cells)))
		start = sort.Search(anchor+1, func(i int) bool { return bounds[i].cells >= bounds[anchor].cells-context })
		limit := bounds[start].cells + maxWidth
		if start > 0 {
			limit--
		}
		if limit < total {
			end = sort.Search(len(bounds), func(i int) bool { return bounds[i].cells > limit-1 }) - 1
		}
	}
	for start < anchor && entry.display[bounds[start].offset] == ' ' {
		start++
	}
	for end > anchor && entry.display[bounds[end].offset-1] == ' ' {
		end--
	}
	if end <= anchor {
		return "", nil
	}

	left, right := "", ""
	if start > 0 {
		left = "…"
	}
	if end < len(bounds)-1 {
		right = "…"
	}
	lo, hi := bounds[start], bounds[end]
	matched := make(map[int]bool)
	for _, term := range terms {
		for from := max(0, lo.folded-len(term)+1); from < hi.folded; {
			at := strings.Index(value[from:min(len(value), hi.folded+len(term)-1)], term)
			if at < 0 {
				break
			}
			at += from
			for i := max(at, lo.folded); i < min(at+len(term), hi.folded); i++ {
				matched[i] = true
			}
			from = at + 1
		}
	}
	excerpt := entry.display[lo.offset:hi.offset]
	positions := make(map[int]bool)
	index, offset := utf8.RuneCountInString(left), lo.folded
	for _, r := range excerpt {
		size := 1
		if r >= utf8.RuneSelf {
			size = len(fold.String(string(r)))
		}
		for i := offset; i < offset+size; i++ {
			if matched[i] {
				positions[index] = true
				break
			}
		}
		index++
		offset += size
	}
	return left + excerpt + right, positions
}

type sessionSearchMatchKind string

const (
	sessionSearchMetadata sessionSearchMatchKind = "metadata"
	sessionSearchContent  sessionSearchMatchKind = "content"
	sessionSearchAncestor sessionSearchMatchKind = "ancestor"
)

type sessionSearchHit struct {
	Index int
	Rank  int
	Kind  sessionSearchMatchKind
}

func sessionMetadataMissingTerms(terms []string, metadata string) []string {
	candidate := []string{normalizeSessionSearchText(metadata)}
	var missing []string
	for _, term := range terms {
		if len(fuzzy.FindNoSort(term, candidate)) == 0 {
			missing = append(missing, term)
		}
	}
	return missing
}

func rankSessionSearchByID(views []sessionView, query string, entries map[string]sessionContentEntry) map[string]sessionSearchHit {
	if strings.TrimSpace(query) == "" {
		return nil
	}
	return prepareSessionSearch(views).byID(query, entries)
}

type sessionSearchCandidates struct {
	ids, metadata, folded []string
}

func prepareSessionSearch(views []sessionView) sessionSearchCandidates {
	c := sessionSearchCandidates{
		ids: make([]string, len(views)), metadata: make([]string, len(views)), folded: make([]string, len(views)),
	}
	fold := cases.Fold()
	for i, view := range views {
		c.ids[i] = view.ID
		c.metadata[i] = norm.NFKC.String(cleanUI(sessionSearchText(view)))
		c.folded[i] = fold.String(strings.Join(strings.Fields(c.metadata[i]), " "))
	}
	return c
}

func (c sessionSearchCandidates) byID(query string, entries map[string]sessionContentEntry) map[string]sessionSearchHit {
	matches := make(map[string]sessionSearchHit)
	for _, hit := range c.rank(query, entries, true) {
		matches[c.ids[hit.Index]] = hit
	}
	return matches
}

func rankSessionSearch(views []sessionView, query string, entries map[string]sessionContentEntry) []sessionSearchHit {
	return prepareSessionSearch(views).rank(query, entries, false)
}

func (c sessionSearchCandidates) rank(query string, entries map[string]sessionContentEntry, distinguishMetadata bool) []sessionSearchHit {
	query = normalizeSessionDisplayText(query)
	hits := make([]sessionSearchHit, 0, len(c.ids))
	if query == "" {
		for i := range c.ids {
			hits = append(hits, sessionSearchHit{i, i, sessionSearchMetadata})
		}
		return hits
	}
	metadata := fuzzy.FindNoSort(query, c.metadata)
	sort.Slice(metadata, func(i, j int) bool {
		if metadata[i].Score == metadata[j].Score {
			return metadata[i].Index < metadata[j].Index
		}
		return metadata[i].Score > metadata[j].Score
	})
	matched := make([]bool, len(c.ids))
	for _, hit := range metadata {
		hits = append(hits, sessionSearchHit{hit.Index, len(hits), sessionSearchMetadata})
		matched[hit.Index] = true
	}
	terms := strings.Fields(cases.Fold().String(query))
	for i, id := range c.ids {
		if matched[i] {
			continue
		}
		body := entries[id].Text
		kind := sessionSearchMetadata
		for _, term := range terms {
			if len(fuzzy.FindNoSort(term, c.folded[i:i+1])) > 0 {
				continue
			}
			if !containsSessionContentTerm(body, term) {
				kind = ""
				break
			}
			kind = sessionSearchContent
		}
		if kind != "" {
			if !distinguishMetadata {
				kind = sessionSearchContent
			}
			hits = append(hits, sessionSearchHit{i, len(hits), kind})
		}
	}
	return hits
}

func containsSessionContentTerm(body, term string) bool {
	// A common prefix can cause many failed comparisons across a transcript
	// before Index falls back to rolling hashes. Reject absent short suffixes
	// first, then verify the complete term.
	const suffixBytes = 12
	return len(term) <= len(body) &&
		(len(term) <= suffixBytes || strings.Contains(body, term[len(term)-suffixBytes:])) &&
		strings.Contains(body, term)
}
