// Package index is the SQLite index built from the note YAML files.
// The index is derived data that can be rebuilt from the YAML files at any
// time, so it is not committed to git.
package index

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"
	_ "modernc.org/sqlite"

	"github.com/ikawaha/ebira/internal/htmltext"
	"github.com/ikawaha/ebira/internal/store"
)

// Mode is a search mode.
type Mode string

const (
	// ModeLike searches substrings with LIKE, without FTS.
	ModeLike Mode = "like"
	// ModeBigram indexes character bigrams in FTS5 and searches substrings.
	// Terms shorter than two characters are searched with LIKE.
	ModeBigram Mode = "bigram"
	// ModeTrigram indexes character trigrams in FTS5 and searches substrings,
	// as the bigram mode does. Terms shorter than three characters, such as
	// many Japanese words, are searched with LIKE.
	ModeTrigram Mode = "trigram"
	// ModeEn indexes English text as words reduced to their stems, and
	// Chinese, Japanese and Korean text as bigrams, in FTS5 (see enTokens).
	// It also searches the trigram table, for parts of words.
	ModeEn Mode = "en"
	// ModeJa indexes Japanese text split into morphemes (by kagome) in FTS5 and
	// searches by morpheme. Stop words and stop tags are dropped.
	ModeJa Mode = "ja"
)

// ngram returns the mode of the n-gram table that the mode keeps besides its
// own, for the substrings that its tokens miss, or "" for none: bigrams for
// the ja mode, and trigrams for the en mode, whose own table has the bigrams
// of Japanese text.
func (m Mode) ngram() Mode {
	switch m {
	case ModeJa:
		return ModeBigram
	case ModeEn:
		return ModeTrigram
	}
	return ""
}

// ParseMode parses s as a Mode.
func ParseMode(s string) (Mode, error) {
	switch m := Mode(s); m {
	case ModeLike, ModeBigram, ModeTrigram, ModeEn, ModeJa:
		return m, nil
	}
	return "", fmt.Errorf("unknown search mode %q (like, bigram, trigram, en, ja)", s)
}

// Summary is an entry of a list or search result.
type Summary struct {
	ID       string
	Notebook string
	// TrashedNotebook is the notebook in the trash that holds the note, for a
	// note of a notebook deleted as a whole (see store.Note.TrashedNotebook).
	TrashedNotebook string
	Title           string
	Tags            []string
	Marks           []string // see store.Note.Marks
	CreatedAt       time.Time
	UpdatedAt       time.Time
	CreatedBy       string // see store.Note.CreatedBy
	// Archived reports whether the note is in the archive on its own (see
	// store.Note.ArchivedAt), not whether its notebook is.
	Archived bool
	// ZennSlug is the slug of the article of Zenn the note was written as,
	// empty when it was not, and ZennPublished whether the article is
	// published rather than a draft (see store.Note.Zenn).
	ZennSlug      string
	ZennPublished bool
	// ZennChanged is whether the note changed since it was written to Zenn
	// last (store.Note.ZennChanged).
	ZennChanged bool
	Pinned      bool // see store.Note.Pinned
	// BodyFormat is the format of the body (store.Note.BodyFormat), empty for
	// Markdown.
	BodyFormat string
	// Snippet is the text the excerpt of a search comes from: the body, or
	// for an HTML note the text taken out of it.
	Snippet string
	// TitleHighlights and SnippetHighlights are the ranges of Title and
	// Snippet matched by the query of a search.
	TitleHighlights   []Span
	SnippetHighlights []Span
}

// Config configures the index.
type Config struct {
	Mode Mode
	// StopWords and StopTags configure the ja mode. StopTags are parts of
	// speech written as the IPA dictionary names of their levels joined by "-",
	// matched exactly (see parsePOS). Nil uses
	// kagome's defaults, which come from Lucene's Japanese analyzer.
	StopWords []string
	StopTags  []string
}

// Index is the SQLite index.
type Index struct {
	db   *sql.DB
	path string
	mode Mode
	an   *analyzer // nil in the like mode
	// fts lists the full-text tables: notes_fts for the search mode (none in
	// the like mode) and, in the ja and en modes, an n-gram table (see
	// Mode.ngram). Search merges
	// their results in this order.
	fts []ftsTable
	// onReplace, if set, is called with the content of a note that Upsert
	// replaced with a different title, tags or body.
	onReplace func(Replaced)
	// markNames maps the names of the marks, by tagKey, to their IDs (see
	// SetMarkNames).
	markMu    sync.Mutex
	markNames map[string]string
}

// Replaced is the content of a note before Upsert replaced it.
type Replaced struct {
	ID        string
	Title     string
	Tags      []string
	Body      string
	UpdatedAt time.Time
}

// OnReplace sets fn to be called, after the change is committed, with the
// content of each note that Upsert replaces with a different title, tags or
// body: by a save, or by a change of the file found by Sync. Moves and
// reordering, which keep the content, do not call it, nor do new notes and
// rebuilds of the index. Set it before the index is used.
func (ix *Index) OnReplace(fn func(Replaced)) { ix.onReplace = fn }

// ftsTable is a full-text table and the analyzer that fills it.
type ftsTable struct {
	name string // table name
	key  string // key in meta of the analyzer fingerprint
	an   *analyzer
}

// ngramTables are the n-gram tables kept besides the table of a mode (see
// Mode.ngram): the bigram table of the ja mode, so that search also finds
// substrings that morphemes miss, such as a city name inside a longer
// administrative name that the dictionary takes as one word, and the trigram
// table of the en mode, for parts of English words, such as a word being
// typed. key is the key in meta of the analyzer fingerprint.
var ngramTables = map[Mode]struct{ name, key string }{
	ModeBigram:  {"notes_bigram", "bigram"},
	ModeTrigram: {"notes_trigram", "trigram"},
}

var (
	//go:embed sql/schema.sql
	schemaSQL string
	//go:embed sql/fts.sql
	ftsSQL string
)

// Open opens the SQLite database at path. If the search mode or the analyzer
// settings differ from the previous ones, the full-text tables are rebuilt.
func Open(ctx context.Context, path string, cfg Config) (*Index, error) {
	an, err := newAnalyzer(cfg)
	if err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ix := &Index{db: db, path: path, mode: cfg.Mode, an: an}
	if an != nil {
		ix.fts = append(ix.fts, ftsTable{name: "notes_fts", key: "fts", an: an})
	}
	if g := cfg.Mode.ngram(); g != "" {
		an, err := newAnalyzer(Config{Mode: g})
		if err != nil {
			db.Close()
			return nil, err
		}
		t := ngramTables[g]
		ix.fts = append(ix.fts, ftsTable{name: t.name, key: t.key, an: an})
	}
	if err := ix.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return ix, nil
}

// Close closes the database.
func (ix *Index) Close() error { return ix.db.Close() }

// Mode returns the search mode.
func (ix *Index) Mode() Mode { return ix.mode }

// schemaVersion is stored as the database's user_version. When it differs,
// all tables are dropped and rebuilt from the YAML files by the next Sync.
const schemaVersion = 16 // 3: notes.seq, contentless full-text tables; 4: notes.trashed_notebook; 5: notes.sort_key, title_key; 6: notes.created_by; 7: notes.import_hash; 8: notes.marks; 9: times in milliseconds; 10: notes.archived; 11: no archive in the inbox; 12: notes.zenn_slug, zenn_published; 13: notes.zenn_changed; 14: notes.pinned; 15: pinned apart from the marks; 16: notes.body_format, text

func (ix *Index) migrate(ctx context.Context) error {
	var v int
	if err := ix.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v != schemaVersion {
		for _, t := range []string{"notes_fts", ngramTables[ModeBigram].name, ngramTables[ModeTrigram].name, "note_tags", "notes", "meta"} {
			if _, err := ix.db.ExecContext(ctx, `DROP TABLE IF EXISTS `+t); err != nil {
				return err
			}
		}
		if _, err := ix.db.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
			return err
		}
	}
	if _, err := ix.db.ExecContext(ctx, schemaSQL); err != nil {
		return err
	}
	main := ftsTable{name: "notes_fts", key: "fts"} // no table in the like mode
	mainFP := string(ModeLike)
	if ix.an != nil {
		main.an, mainFP = ix.an, ix.an.fingerprint
	}
	if err := ix.migrateFTS(ctx, main, mainFP); err != nil {
		return err
	}
	// The n-gram table of the mode, if any, is kept up to date, and the
	// other one is dropped.
	for _, g := range []Mode{ModeBigram, ModeTrigram} {
		t := ftsTable{name: ngramTables[g].name, key: ngramTables[g].key}
		fp := ""
		if len(ix.fts) > 1 && ix.fts[1].name == t.name {
			t, fp = ix.fts[1], ix.fts[1].an.fingerprint
		}
		if err := ix.migrateFTS(ctx, t, fp); err != nil {
			return err
		}
	}
	return nil
}

// migrateFTS rebuilds the full-text table t when the fingerprint stored for it
// differs from cur. A table without an analyzer is dropped.
func (ix *Index) migrateFTS(ctx context.Context, t ftsTable, cur string) error {
	var prev string
	err := ix.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, t.key).Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if prev == cur {
		return nil
	}
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+t.name); err != nil {
		return err
	}
	if t.an != nil {
		if _, err := tx.ExecContext(ctx, strings.ReplaceAll(ftsSQL, "{{table}}", t.name)); err != nil {
			return fmt.Errorf("create %s: %w", t.name, err)
		}
		rows, err := tx.QueryContext(ctx, `SELECT n.seq, n.title, `+searchText+` FROM notes n`)
		if err != nil {
			return err
		}
		type row struct {
			seq         int64
			title, body string
		}
		var all []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.seq, &r.title, &r.body); err != nil {
				rows.Close()
				return err
			}
			all = append(all, r)
		}
		rows.Close()
		for _, r := range all {
			if err := insertFTS(ctx, tx, t, r.seq, r.title, r.body); err != nil {
				return err
			}
		}
	}
	if cur == "" {
		_, err = tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, t.key)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, t.key, cur)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// insertFTS adds a note, whose notes.seq is seq, to the full-text table t.
func insertFTS(ctx context.Context, tx *sql.Tx, t ftsTable, seq int64, title, body string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO `+t.name+` (rowid, title, body) VALUES (?, ?, ?)`, seq, t.an.analyze(title), t.an.analyze(body))
	return err
}

// Upsert puts the note into the index. f is the note's file information, used
// by later Syncs to detect changes.
func (ix *Index) Upsert(ctx context.Context, n *store.Note, f store.File) error {
	tags, err := json.Marshal(n.Tags)
	if err != nil {
		return err
	}
	cleaned := store.CleanMarks(n.Marks)
	if cleaned == nil {
		cleaned = []string{}
	}
	marks, err := json.Marshal(cleaned)
	if err != nil {
		return err
	}
	var zennSlug string
	var zennPublished bool
	if n.Zenn != nil {
		zennSlug, zennPublished = n.Zenn.Slug, n.Zenn.Published
	}
	zennChanged := n.ZennChanged()
	// The body stays as it is, HTML and all, as the history takes the body
	// before a change from it; the search uses the text of an HTML note.
	var text string
	searched := n.Body
	if n.IsHTML() {
		text = htmltext.Extract(n.Body)
		searched = text
	}
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old *Replaced
	if ix.onReplace != nil {
		if old, err = replaced(ctx, tx, n, string(tags)); err != nil {
			return err
		}
	}
	// An update keeps the note's seq, and so its rowid in the full-text tables.
	var seq int64
	if err := tx.QueryRowContext(ctx, `
INSERT INTO notes (id, notebook, trashed_notebook, title, tags, marks, body, created_at, updated_at, sort_key, title_key, created_by, archived, import_hash, zenn_slug, zenn_published, zenn_changed, pinned, body_format, text, file_mtime, file_size)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
	notebook = excluded.notebook, trashed_notebook = excluded.trashed_notebook, title = excluded.title, tags = excluded.tags, marks = excluded.marks, body = excluded.body,
	created_at = excluded.created_at, updated_at = excluded.updated_at, sort_key = excluded.sort_key, title_key = excluded.title_key,
	created_by = excluded.created_by, archived = excluded.archived, import_hash = excluded.import_hash, zenn_slug = excluded.zenn_slug, zenn_published = excluded.zenn_published, zenn_changed = excluded.zenn_changed, pinned = excluded.pinned, body_format = excluded.body_format, text = excluded.text, file_mtime = excluded.file_mtime, file_size = excluded.file_size
RETURNING seq`,
		n.ID, n.Notebook, n.TrashedNotebook, n.Title, string(tags), string(marks), n.Body, formatTime(n.CreatedAt), formatTime(n.UpdatedAt), n.SortKey(), titleKey(n.Title), n.CreatedBy, n.InArchive(), n.ImportHash, zennSlug, zennPublished, zennChanged, n.Pinned, n.BodyFormat, text, f.ModTime.UnixNano(), f.Size,
	).Scan(&seq); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM note_tags WHERE id = ?`, n.ID); err != nil {
		return err
	}
	for _, t := range n.Tags {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO note_tags (id, tag) VALUES (?, ?)`, n.ID, t); err != nil {
			return err
		}
	}
	for _, t := range ix.fts {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t.name+` WHERE rowid = ?`, seq); err != nil {
			return err
		}
		if err := insertFTS(ctx, tx, t, seq, n.Title, searched); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if old != nil {
		ix.onReplace(*old)
	}
	return nil
}

// replaced returns the content of note n in the index if n replaces it with a
// different title, tags (as JSON) or body, or nil.
func replaced(ctx context.Context, tx *sql.Tx, n *store.Note, tags string) (*Replaced, error) {
	var title, oldTags, body, updated string
	err := tx.QueryRowContext(ctx, `SELECT title, tags, body, updated_at FROM notes WHERE id = ?`, n.ID).Scan(&title, &oldTags, &body, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if title == n.Title && oldTags == tags && body == n.Body {
		return nil, nil
	}
	r := &Replaced{ID: n.ID, Title: title, Body: body}
	if err := json.Unmarshal([]byte(oldTags), &r.Tags); err != nil {
		return nil, err
	}
	r.UpdatedAt, _ = time.Parse(time.RFC3339, updated) // a broken time is left zero
	return r, nil
}

// Delete removes the note from the index.
func (ix *Index) Delete(ctx context.Context, id string) error {
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var seq int64
	err = tx.QueryRowContext(ctx, `DELETE FROM notes WHERE id = ? RETURNING seq`, id).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // not in the index
	}
	if err != nil {
		return err
	}
	for _, t := range ix.fts {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t.name+` WHERE rowid = ?`, seq); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SyncResult is the result of Sync. Added, Updated and Removed hold note IDs.
type SyncResult struct {
	Added, Updated, Removed []string
	Errors                  []string
}

// Sync brings the index in line with the notes directory. Notes whose
// notebook, file modification time and size are unchanged are not read again.
// An ID used in more than one notebook is reported and left as it is in the
// index until the duplicate is resolved.
func (ix *Index) Sync(ctx context.Context, s *store.Store) (*SyncResult, error) {
	files, err := s.Scan()
	if err != nil {
		return nil, err
	}
	type state struct {
		notebook, trashed string
		mtime, size       int64
	}
	known := map[string]state{}
	rows, err := ix.db.QueryContext(ctx, `SELECT id, notebook, trashed_notebook, file_mtime, file_size FROM notes`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var st state
		if err := rows.Scan(&id, &st.notebook, &st.trashed, &st.mtime, &st.size); err != nil {
			rows.Close()
			return nil, err
		}
		known[id] = st
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	where := map[string][]string{} // ID -> notebooks
	for _, f := range files {
		where[f.ID] = append(where[f.ID], f.Notebook)
	}
	res := &SyncResult{Errors: []string{}}
	for _, f := range files {
		k, ok := known[f.ID]
		if nbs := where[f.ID]; len(nbs) > 1 {
			if f.Notebook == nbs[0] {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %s in %s", store.ErrDuplicate, f.ID, strings.Join(nbs, ", ")))
			}
			delete(known, f.ID)
			continue
		}
		delete(known, f.ID)
		if ok && k == (state{f.Notebook, f.TrashedNotebook, f.ModTime.UnixNano(), f.Size}) {
			continue
		}
		n, err := s.LoadFile(f) // a duplicate ID was skipped above
		if err != nil {
			res.Errors = append(res.Errors, err.Error())
			continue
		}
		if err := ix.Upsert(ctx, n, f); err != nil {
			return nil, err
		}
		if ok {
			res.Updated = append(res.Updated, f.ID)
		} else {
			res.Added = append(res.Added, f.ID)
		}
	}
	for id := range known {
		if err := ix.Delete(ctx, id); err != nil {
			return nil, err
		}
		res.Removed = append(res.Removed, id)
	}
	return res, nil
}

// notebookCond returns the condition for the notebook filter: an empty
// notebook means all notebooks except the trash and those in exclude. The
// trash means the notes deleted on their own, not those of the notebooks in
// the trash (see ListTrashedNotebook).
func notebookCond(notebook string, exclude []string) (string, []any) {
	if notebook == store.Trash {
		return `n.notebook = ? AND n.trashed_notebook = ''`, []any{notebook}
	}
	if notebook != "" {
		return `n.notebook = ?`, []any{notebook}
	}
	args := []any{store.Trash}
	for _, nb := range exclude {
		args = append(args, nb)
	}
	return `n.notebook NOT IN (?` + strings.Repeat(", ?", len(args)-1) + `)`, args
}

// notebookTreeCond is notebookCond for notebook and its sub notebooks, but
// those in exclude, as searches and tags take them in.
func notebookTreeCond(notebook string, exclude []string) (string, []any) {
	if notebook == "" || notebook == store.Trash || strings.Contains(notebook, "/") {
		return notebookCond(notebook, exclude)
	}
	// substr, not LIKE: IDs have underscores, which LIKE takes as wildcards.
	cond := `(n.notebook = ? OR substr(n.notebook, 1, ?) = ?)`
	args := []any{notebook, len(notebook) + 1, notebook + "/"}
	if len(exclude) > 0 {
		cond += ` AND n.notebook NOT IN (?` + strings.Repeat(", ?", len(exclude)-1) + `)`
		for _, nb := range exclude {
			args = append(args, nb)
		}
	}
	return cond, args
}

// ImportedNote returns the ID of a note imported from a file with the hash,
// outside the notebooks in exclude, and whether there is one. The trash
// counts unless excluded, so that a file is not imported again after its
// note was deleted.
func (ix *Index) ImportedNote(ctx context.Context, hash string, exclude ...string) (string, bool, error) {
	if hash == "" {
		return "", false, nil
	}
	q := `SELECT id FROM notes WHERE import_hash = ?`
	args := []any{hash}
	if len(exclude) > 0 {
		q += ` AND notebook NOT IN (?` + strings.Repeat(", ?", len(exclude)-1) + `)`
		for _, nb := range exclude {
			args = append(args, nb)
		}
	}
	var id string
	err := ix.db.QueryRowContext(ctx, q+` ORDER BY created_at, id LIMIT 1`, args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// ZennNote returns the ID of a note other than id written to Zenn as the
// article with slug, including in the trash, and whether there is one.
func (ix *Index) ZennNote(ctx context.Context, slug, id string) (string, bool, error) {
	var other string
	err := ix.db.QueryRowContext(ctx, `SELECT id FROM notes WHERE zenn_slug = ? AND id <> ? ORDER BY id LIMIT 1`, slug, id).Scan(&other)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return other, err == nil, err
}

// Bodies calls fn with the ID, title and body of every note, including those
// in the trash, in no particular order.
func (ix *Index) Bodies(ctx context.Context, fn func(id, title, body string) error) error {
	rows, err := ix.db.QueryContext(ctx, `SELECT id, title, body FROM notes`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, body string
		if err := rows.Scan(&id, &title, &body); err != nil {
			return err
		}
		if err := fn(id, title, body); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Count is the number of notes of a notebook: Notes but those put in the
// archive on their own, which are Archived.
type Count struct {
	Notes, Archived int
}

// Counts returns the number of notes per notebook. The count of the trash is
// of the notes deleted on their own (see TrashedNotebookCounts).
func (ix *Index) Counts(ctx context.Context) (map[string]Count, error) {
	rows, err := ix.db.QueryContext(ctx, `SELECT notebook, sum(archived = 0), sum(archived) FROM notes WHERE trashed_notebook = '' GROUP BY notebook`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]Count{}
	for rows.Next() {
		var nb string
		var c Count
		if err := rows.Scan(&nb, &c.Notes, &c.Archived); err != nil {
			return nil, err
		}
		counts[nb] = c
	}
	return counts, rows.Err()
}

// TagCount is a tag with the number of notes that have it.
type TagCount struct {
	Name  string
	Count int
}

// Tags returns the tags of the notes in notebook and its sub notebooks (all
// but the trash if empty), but those in exclude, taken by a, with their note
// counts, sorted by name as titles are.
func (ix *Index) Tags(ctx context.Context, notebook string, a Archive, exclude ...string) ([]TagCount, error) {
	cond, args := a.and(notebookTreeCond(notebook, exclude))
	rows, err := ix.db.QueryContext(ctx, `SELECT t.tag, count(*) FROM note_tags t JOIN notes n ON n.id = t.id WHERE `+cond+` GROUP BY t.tag`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tags := []TagCount{}
	for rows.Next() {
		var t TagCount
		if err := rows.Scan(&t.Name, &t.Count); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(tags, func(a, b TagCount) int {
		return cmp.Or(strings.Compare(titleKey(a.Name), titleKey(b.Name)), strings.Compare(a.Name, b.Name))
	})
	return tags, nil
}

// summaryColumns are the columns that query scans.
const summaryColumns = `n.id, n.notebook, n.trashed_notebook, n.title, n.tags, n.marks, n.created_at, n.updated_at, n.created_by, n.archived, n.zenn_slug, n.zenn_published, n.zenn_changed, n.pinned, n.body_format`

// searchText is the text of a note (with the alias n) that searches match
// and excerpts come from: the body, or for an HTML note the text taken out of
// it, so that tags, styles and scripts are not found.
const searchText = `(CASE WHEN n.body_format = 'html' THEN n.text ELSE n.body END)`

// orderBy returns the ORDER BY clause of a list in the order sort (one of
// store.Sorts; empty for store.SortOrder), with the pinned notes first if pin
// is true. The ID breaks ties, so that the order is stable.
func orderBy(sort string, pin bool) (string, error) {
	first := ` ORDER BY `
	if pin {
		first += `n.pinned DESC, `
	}
	switch sort {
	case "", store.SortOrder:
		return first + `n.sort_key DESC, n.id`, nil
	case store.SortCreated:
		return first + `n.created_at DESC, n.id`, nil
	case store.SortUpdated:
		return first + `n.updated_at DESC, n.id`, nil
	case store.SortTitle:
		return first + `n.title_key, n.id`, nil
	}
	return "", fmt.Errorf("unknown sort %q", sort)
}

// pins reports whether a list of notebook (all if empty) with tag, taken by
// a, puts the pinned notes first: those of a notebook do, but not all the
// notes, those of a tag, the trash or the archive.
func pins(notebook, tag string, a Archive) bool {
	return notebook != "" && notebook != store.Trash && tag == "" && a.Mode != ArchiveOnly
}

// titleKey returns the key of title for sorting by title: NFKC, so that
// full-width and half-width forms sort together, and lower-cased.
func titleKey(title string) string { return strings.ToLower(norm.NFKC.String(title)) }

// List returns notes in notebook (all but the trash and exclude if empty)
// taken by a, in the order sort, and the number of all of them.
func (ix *Index) List(ctx context.Context, notebook, tag, sort string, a Archive, limit, offset int, exclude ...string) ([]*Summary, int, error) {
	return ix.Filter(ctx, "", notebook, tag, sort, a, limit, offset, exclude...)
}

// Filter is List of the notes matching q as Search finds them, kept in the
// order of the list; an empty q lists them all. Unlike Search, a notebook
// does not take in its sub notebooks, and matches are not highlighted. The
// pinned notes of a notebook come first (see pins).
func (ix *Index) Filter(ctx context.Context, q, notebook, tag, sort string, a Archive, limit, offset int, exclude ...string) ([]*Summary, int, error) {
	filter, fargs, a, err := ix.filterCond(ctx, q, a)
	if err != nil {
		return nil, 0, err
	}
	pin := pins(notebook, tag, a)
	cond, args := a.and(notebookCond(notebook, exclude))
	res, total, err := ix.list(ctx, cond, args, filter, fargs, tag, sort, pin, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	ix.highlightTitles(q, res)
	return res, total, nil
}

// highlightTitles sets the title highlights of the notes res filtered by q.
func (ix *Index) highlightTitles(q string, res []*Summary) {
	found := ParseQuery(q).found()
	if len(found) == 0 {
		return
	}
	h := ix.highlighter(found)
	for _, s := range res {
		s.TitleHighlights = h.find(s.Title)
	}
}

// ListTrashedNotebook returns the notes of notebook nb in the trash in the
// order sort, and the number of all of them.
func (ix *Index) ListTrashedNotebook(ctx context.Context, nb, tag, sort string, limit, offset int) ([]*Summary, int, error) {
	return ix.FilterTrashedNotebook(ctx, "", nb, tag, sort, limit, offset)
}

// FilterTrashedNotebook is ListTrashedNotebook of the notes matching q, as
// Filter takes it.
func (ix *Index) FilterTrashedNotebook(ctx context.Context, q, nb, tag, sort string, limit, offset int) ([]*Summary, int, error) {
	filter, fargs, _, err := ix.filterCond(ctx, q, Archive{Mode: ArchiveInclude})
	if err != nil {
		return nil, 0, err
	}
	res, total, err := ix.list(ctx, `n.notebook = ? AND n.trashed_notebook = ?`, []any{store.Trash, nb}, filter, fargs, tag, sort, false, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	ix.highlightTitles(q, res)
	return res, total, nil
}

// Matching returns the notes of notebook (without its sub notebooks) taken by
// a and matching q, as Filter lists them.
func (ix *Index) Matching(ctx context.Context, q, notebook string, a Archive) (map[string]bool, error) {
	filter, fargs, a, err := ix.filterCond(ctx, q, a)
	if err != nil {
		return nil, err
	}
	cond, args := a.and(notebookCond(notebook, nil))
	if filter != "" {
		cond, args = cond+` AND `+filter, append(args, fargs...)
	}
	rows, err := ix.db.QueryContext(ctx, `SELECT n.id FROM notes n WHERE `+cond, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		res[id] = true
	}
	return res, rows.Err()
}

func (ix *Index) list(ctx context.Context, cond string, args []any, filter string, fargs []any, tag, sort string, pin bool, limit, offset int) ([]*Summary, int, error) {
	order, err := orderBy(sort, pin)
	if err != nil {
		return nil, 0, err
	}
	if tag != "" {
		cond += ` AND n.id IN (SELECT id FROM note_tags WHERE tag = ?)`
		args = append(args, tag)
	}
	if filter != "" {
		cond += ` AND ` + filter
		args = append(args, fargs...)
	}
	var total int
	if err := ix.db.QueryRowContext(ctx, `SELECT count(*) FROM notes n WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	res, err := ix.query(ctx, `SELECT `+summaryColumns+`, '' FROM notes n WHERE `+cond+order+` LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	return res, total, nil
}

// SortKey is a note's key in the manual order (store.Note.SortKey), and
// whether the note is pinned (store.Note.Pinned).
type SortKey struct {
	ID     string
	Key    int64
	Pinned bool
}

// SortKeys returns the keys of the notes in notebook (the notes deleted on
// their own for the trash) in the manual order, highest first, the pinned
// notes first unless in the trash.
func (ix *Index) SortKeys(ctx context.Context, notebook string) ([]SortKey, error) {
	cond, args := notebookCond(notebook, nil)
	order, err := orderBy(store.SortOrder, notebook != store.Trash)
	if err != nil {
		return nil, err
	}
	rows, err := ix.db.QueryContext(ctx, `SELECT n.id, n.sort_key, n.pinned FROM notes n WHERE `+cond+order, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var res []SortKey
	for rows.Next() {
		var k SortKey
		if err := rows.Scan(&k.ID, &k.Key, &k.Pinned); err != nil {
			return nil, err
		}
		res = append(res, k)
	}
	return res, rows.Err()
}

// TrashedNotebookCounts returns the number of notes per notebook in the trash.
func (ix *Index) TrashedNotebookCounts(ctx context.Context) (map[string]int, error) {
	rows, err := ix.db.QueryContext(ctx, `SELECT trashed_notebook, count(*) FROM notes WHERE notebook = ? AND trashed_notebook <> '' GROUP BY trashed_notebook`, store.Trash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var nb string
		var c int
		if err := rows.Scan(&nb, &c); err != nil {
			return nil, err
		}
		counts[nb] = c
	}
	return counts, rows.Err()
}

// Search finds notes in notebook and its sub notebooks (all but the trash if
// empty), but those in exclude, matching q
// (see ParseQuery), whose terms and tags are combined with AND but for
// those joined with OR, and with tag if not empty. total is the number of matched notes. In the ja and en
// modes, notes found only by bigrams (substrings that morphemes or words
// miss) follow the notes found by morphemes or words. A query of tags alone
// lists the notes with them, last updated first. a takes the archive in or
// leaves it out, and in:archive in q takes only the archive.
func (ix *Index) Search(ctx context.Context, q, notebook, tag string, a Archive, limit int, exclude ...string) (res []*Summary, total int, err error) {
	query := ParseQuery(q)
	terms, tags := query.Terms, query.Tags
	if tag != "" {
		tags = append(tags, tag)
	}
	if query.empty() && tag == "" {
		return []*Summary{}, 0, nil
	}
	if query.InArchive {
		a.Mode = ArchiveOnly
	}
	forms, conds, tagArgs, err := ix.queryConds(ctx, query, tags)
	if err != nil {
		return nil, 0, err
	}
	if cond, args := a.cond(); cond != "" {
		conds = append(conds, cond)
		tagArgs = append(tagArgs, args...)
	}
	tagWhere := strings.Join(conds, " AND ")
	var ids []string
	seen := map[string]bool{}
	found := query.found()
	tables := ix.fts
	if len(tables) == 0 || len(found) == 0 {
		tables = []ftsTable{{}} // the like mode, or no terms to match
	}
	for _, t := range tables {
		found, err := ix.searchIDs(ctx, t, terms, query.Or, forms, notebook, tagWhere, tagArgs, exclude)
		if err != nil {
			return nil, 0, err
		}
		for _, id := range found {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	total = len(ids)
	if res, err = ix.summaries(ctx, ids[:min(limit, len(ids))]); err != nil {
		return nil, 0, err
	}
	h := ix.highlighter(found)
	for _, s := range res {
		s.TitleHighlights = h.find(s.Title)
		s.Snippet, s.SnippetHighlights = snippet(s.Snippet, h.findInBody(s.Snippet, true))
	}
	return res, total, nil
}

// searchIDs returns the IDs of the notes matching terms and one of each group
// of or in the full-text table t, best first, or with LIKE by update time
// when t has no analyzer, and the condition tagWhere on the tags (see
// tagCond). forms are the tags in the index by their keys (see tagForms).
func (ix *Index) searchIDs(ctx context.Context, t ftsTable, terms []string, or [][]Alt, forms map[string][]any, notebook, tagWhere string, tagArgs []any, exclude []string) ([]string, error) {
	var (
		from  = `notes n`
		order = `n.updated_at DESC`
	)
	match, where, args := ix.termConds(t, terms, or, forms)
	if len(match) > 0 {
		from = t.name + ` f JOIN notes n ON n.seq = f.rowid`
		where = append(where, t.name+` MATCH ?`)
		args = append(args, strings.Join(match, " AND "))
		order = `bm25(` + t.name + `, 0.0, 5.0, 1.0)` // weight title matches higher
	}
	nbCond, nbArgs := notebookTreeCond(notebook, exclude)
	where = append(where, nbCond)
	args = append(args, nbArgs...)
	if tagWhere != "" {
		where = append(where, tagWhere)
		args = append(args, tagArgs...)
	}
	rows, err := ix.db.QueryContext(ctx, `SELECT n.id FROM `+from+` WHERE `+strings.Join(where, " AND ")+` ORDER BY `+order+`, n.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// queryConds returns the conditions of query besides the terms to find: the
// tags (those of query and tags) and the marks, and what to leave out, with
// their arguments, and the tags in the index by their keys (see tagForms).
func (ix *Index) queryConds(ctx context.Context, query Query, tags []string) (forms map[string][]any, conds []string, args []any, err error) {
	orTags := false
	for _, g := range query.Or {
		for _, a := range g {
			orTags = orTags || a.Kind == AltTag
		}
	}
	if forms, err = ix.tagForms(ctx, len(tags)+len(query.NotTags) > 0 || orTags); err != nil {
		return nil, nil, nil, err
	}
	add := func(cond string, condArgs []any) {
		if cond != "" {
			conds = append(conds, cond)
			args = append(args, condArgs...)
		}
	}
	add(tagCond(forms, tags))
	add(ix.markCond(query.Marks))
	add(notTagCond(forms, query.NotTags))
	add(ix.notMarkCond(query.NotMarks))
	add(ix.notTermCond(query.NotTerms))
	return forms, conds, args, nil
}

// termConds returns what a note matches in the full-text table t to have the
// terms and one of each group of or: the phrases to MATCH in t, and the other
// conditions with their arguments.
func (ix *Index) termConds(t ftsTable, terms []string, or [][]Alt, forms map[string][]any) (match, where []string, args []any) {
	for _, term := range terms {
		// A term with no tokens (a single character in the bigram mode, only
		// stop words in the ja mode, or only symbols) is searched with LIKE
		// so that it still narrows the result.
		if t.an != nil {
			if tokens := t.an.query(term); tokens != "" {
				match = append(match, phrase(tokens))
				continue
			}
		}
		where = append(where, `(n.title LIKE ? ESCAPE '\' OR `+searchText+` LIKE ? ESCAPE '\')`)
		p := "%" + escapeLike(term) + "%"
		args = append(args, p, p)
	}
	for _, g := range or {
		if phrases := t.phrases(g); phrases != nil {
			match = append(match, "("+strings.Join(phrases, " OR ")+")")
			continue
		}
		var parts []string
		for _, a := range g {
			cond, condArgs := ix.altCond(t, forms, a)
			parts = append(parts, cond)
			args = append(args, condArgs...)
		}
		where = append(where, "("+strings.Join(parts, " OR ")+")")
	}
	return match, where, args
}

// filterCond returns the condition that a note matches q as Search finds
// notes, but for the order, "" if q asks for nothing, and a as in:archive in q
// changes it.
func (ix *Index) filterCond(ctx context.Context, q string, a Archive) (string, []any, Archive, error) {
	query := ParseQuery(q)
	if query.InArchive {
		a.Mode = ArchiveOnly
	}
	forms, conds, args, err := ix.queryConds(ctx, query, query.Tags)
	if err != nil {
		return "", nil, a, err
	}
	if len(query.Terms)+len(query.Or) > 0 {
		// A note found in any of the full-text tables, as Search merges them.
		tables := ix.fts
		if len(tables) == 0 {
			tables = []ftsTable{{}}
		}
		var found []string
		for _, t := range tables {
			match, where, targs := ix.termConds(t, query.Terms, query.Or, forms)
			if len(match) > 0 {
				where = append([]string{`n.seq IN (SELECT rowid FROM ` + t.name + ` WHERE ` + t.name + ` MATCH ?)`}, where...)
				targs = append([]any{strings.Join(match, " AND ")}, targs...)
			}
			found = append(found, "("+strings.Join(where, " AND ")+")")
			args = append(args, targs...)
		}
		conds = append(conds, "("+strings.Join(found, " OR ")+")")
	}
	return strings.Join(conds, " AND "), args, a, nil
}

// phrases returns the phrases of the terms of group to match in t, or nil if t
// has no analyzer, or the group holds a tag, a mark or a term with no tokens.
func (t ftsTable) phrases(group []Alt) []string {
	if t.an == nil {
		return nil
	}
	var phrases []string
	for _, a := range group {
		if a.Kind != AltTerm {
			return nil
		}
		tokens := t.an.query(a.Value)
		if tokens == "" {
			return nil
		}
		phrases = append(phrases, phrase(tokens))
	}
	return phrases
}

// altCond returns the condition that a note has a, a term matched in t as
// searchIDs matches terms, a tag or a mark, and its arguments.
func (ix *Index) altCond(t ftsTable, forms map[string][]any, a Alt) (string, []any) {
	switch a.Kind {
	case AltTag:
		return tagCond(forms, []string{a.Value})
	case AltMark:
		return ix.markCond([]string{a.Value})
	}
	if t.an != nil {
		if tokens := t.an.query(a.Value); tokens != "" {
			return `n.seq IN (SELECT rowid FROM ` + t.name + ` WHERE ` + t.name + ` MATCH ?)`, []any{phrase(tokens)}
		}
	}
	p := "%" + escapeLike(a.Value) + "%"
	return `(n.title LIKE ? ESCAPE '\' OR ` + searchText + ` LIKE ? ESCAPE '\')`, []any{p, p}
}

// SetMarkNames sets the names of the marks, by their IDs (store.Config.Marks),
// so that a search can ask for a mark by its name, such as mark:important.
func (ix *Index) SetMarkNames(names map[string]string) {
	byName := map[string]string{}
	for id, name := range names {
		if store.ValidMark(id) && name != "" {
			byName[tagKey(name)] = id
		}
	}
	ix.markMu.Lock()
	ix.markNames = byName
	ix.markMu.Unlock()
}

// markCond returns the condition that a note has all the marks, each given by
// its ID or its name, compared by tagKey, and its arguments; "" without marks.
func (ix *Index) markCond(marks []string) (string, []any) {
	if len(marks) == 0 {
		return "", nil
	}
	ix.markMu.Lock()
	byName := ix.markNames
	ix.markMu.Unlock()
	var conds []string
	var args []any
	for _, m := range marks {
		id := tagKey(m)
		if !store.ValidMark(id) {
			if id = byName[tagKey(m)]; id == "" {
				return "0", nil // no such mark
			}
		}
		conds = append(conds, `EXISTS (SELECT 1 FROM json_each(n.marks) WHERE value = ?)`)
		args = append(args, id)
	}
	return strings.Join(conds, " AND "), args
}

// tagForms returns the tags in the index by their keys (tagKey), as they are
// written in the notes; none unless needed.
func (ix *Index) tagForms(ctx context.Context, needed bool) (map[string][]any, error) {
	if !needed {
		return nil, nil
	}
	rows, err := ix.db.QueryContext(ctx, `SELECT DISTINCT tag FROM note_tags`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byKey := map[string][]any{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		byKey[tagKey(t)] = append(byKey[tagKey(t)], t)
	}
	return byKey, rows.Err()
}

// hasTag returns the condition that a note has a tag written as one of
// forms, and its arguments.
func hasTag(forms []any) (string, []any) {
	return `n.id IN (SELECT id FROM note_tags WHERE tag IN (?` + strings.Repeat(", ?", len(forms)-1) + `))`, forms
}

// tagCond returns the condition that a note has all the tags, compared by
// tagKey with the tags in the index by their keys (see tagForms), and its
// arguments; "" without tags.
func tagCond(byKey map[string][]any, tags []string) (string, []any) {
	var conds []string
	var args []any
	for _, t := range tags {
		forms := byKey[tagKey(t)]
		if len(forms) == 0 {
			return "0", nil // no note has the tag
		}
		cond, a := hasTag(forms)
		conds = append(conds, cond)
		args = append(args, a...)
	}
	return strings.Join(conds, " AND "), args
}

// notTagCond returns the condition that a note has none of the tags, as
// tagCond compares them, and its arguments; "" without tags.
func notTagCond(byKey map[string][]any, tags []string) (string, []any) {
	var conds []string
	var args []any
	for _, t := range tags {
		if forms := byKey[tagKey(t)]; len(forms) > 0 { // else no note has it
			cond, a := hasTag(forms)
			conds = append(conds, "NOT "+cond)
			args = append(args, a...)
		}
	}
	return strings.Join(conds, " AND "), args
}

// notMarkCond returns the condition that a note has none of the marks, each
// given as markCond takes it, and its arguments; "" without marks.
func (ix *Index) notMarkCond(marks []string) (string, []any) {
	var conds []string
	var args []any
	for _, m := range marks {
		if cond, a := ix.markCond([]string{m}); cond != "0" { // else no such mark
			conds = append(conds, "NOT "+cond)
			args = append(args, a...)
		}
	}
	return strings.Join(conds, " AND "), args
}

// notTermCond returns the condition that a note matches none of the terms,
// and its arguments; "" without terms. A note is left out when a search for
// the term would find it in any of the full-text tables, or with LIKE where a
// table finds no tokens in the term, as searchIDs matches terms.
func (ix *Index) notTermCond(terms []string) (string, []any) {
	var conds []string
	var args []any
	like := func() (string, []any) {
		p := "%" + escapeLike(terms[0]) + "%"
		return `n.title LIKE ? ESCAPE '\' OR ` + searchText + ` LIKE ? ESCAPE '\'`, []any{p, p}
	}
	for ; len(terms) > 0; terms = terms[1:] {
		var parts []string
		var a []any
		liked := false
		for _, t := range ix.fts {
			if tokens := t.an.query(terms[0]); tokens != "" {
				parts = append(parts, `n.seq IN (SELECT rowid FROM `+t.name+` WHERE `+t.name+` MATCH ?)`)
				a = append(a, phrase(tokens))
				continue
			}
			if !liked {
				cond, la := like()
				parts, a, liked = append(parts, cond), append(a, la...), true
			}
		}
		if len(ix.fts) == 0 {
			cond, la := like()
			parts, a = append(parts, cond), append(a, la...)
		}
		conds = append(conds, `NOT (`+strings.Join(parts, " OR ")+`)`)
		args = append(args, a...)
	}
	return strings.Join(conds, " AND "), args
}

// summaries returns the summaries of the notes ids in that order, with the
// body in Snippet.
func (ix *Index) summaries(ctx context.Context, ids []string) ([]*Summary, error) {
	if len(ids) == 0 {
		return []*Summary{}, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	got, err := ix.query(ctx, `SELECT `+summaryColumns+`, `+searchText+` FROM notes n WHERE n.id IN (?`+strings.Repeat(", ?", len(ids)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*Summary, len(got))
	for _, s := range got {
		byID[s.ID] = s
	}
	res := make([]*Summary, 0, len(ids))
	for _, id := range ids {
		if s := byID[id]; s != nil {
			res = append(res, s)
		}
	}
	return res, nil
}

// highlighter returns the highlighter of the search: the matches of every
// full-text table, merged.
func (ix *Index) highlighter(terms []string) highlighters {
	if len(ix.fts) == 0 {
		return highlighters{newHighlighter(nil, terms)}
	}
	var hs highlighters
	for _, t := range ix.fts {
		hs = append(hs, newHighlighter(t.an, terms))
	}
	return hs
}

// Highlight returns the ranges of title and body matched by the query q, as
// Search matches them; its tags match nothing in the text.
func (ix *Index) Highlight(q, title, body string) (titleSpans, bodySpans []Span) {
	h := ix.highlighter(ParseQuery(q).found())
	return h.find(title), h.findInBody(body, false)
}

// query runs q, which must select summaryColumns and the body (stored in
// Snippet).
func (ix *Index) query(ctx context.Context, q string, args ...any) ([]*Summary, error) {
	rows, err := ix.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := []*Summary{}
	for rows.Next() {
		var s Summary
		var tags, marks, created, updated string
		if err := rows.Scan(&s.ID, &s.Notebook, &s.TrashedNotebook, &s.Title, &tags, &marks, &created, &updated, &s.CreatedBy, &s.Archived, &s.ZennSlug, &s.ZennPublished, &s.ZennChanged, &s.Pinned, &s.BodyFormat, &s.Snippet); err != nil {
			return nil, err
		}
		if s.CreatedAt, err = time.Parse(time.RFC3339, created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(tags), &s.Tags); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(marks), &s.Marks); err != nil {
			return nil, err
		}
		if s.UpdatedAt, err = time.Parse(time.RFC3339, updated); err != nil {
			return nil, err
		}
		res = append(res, &s)
	}
	return res, rows.Err()
}

func formatTime(t time.Time) string { return store.FormatTime(t) }

// phrase quotes s as an FTS5 phrase ("...").
func phrase(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
