// Package service implements the notes service (gen/notes.Service).
// The YAML files are the source of truth; the SQLite index follows them.
package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"

	gennotes "github.com/ikawaha/ebira/gen/notes"
	"github.com/ikawaha/ebira/internal/history"
	"github.com/ikawaha/ebira/internal/importer"
	"github.com/ikawaha/ebira/internal/index"
	"github.com/ikawaha/ebira/internal/store"
)

// Notes implements the notes service.
type Notes struct {
	mu      sync.Mutex // serializes writes to files and the index
	gitMu   sync.Mutex // serializes syncs with git
	store   *store.Store
	index   *index.Index
	history *history.Store // earlier versions of notes; nil keeps none (see SetHistory)
	events  *broker
	now     func() time.Time
	nbState string          // last known notebook list, for notebooks events
	private map[string]bool // the private notebooks of nbState, for private_lost events
	// previewCSS is the path of the CSS file for the preview of the web UI
	// (see SetPreviewCSS).
	previewCSS string
	// markNames are the names of the marks, by their IDs, from the settings
	// of the notes (see SetMarkNames).
	markNames map[string]string
	// settings tells how to check the settings and restart the server (see
	// SetSettings).
	settings Settings
	// uploads are the files AI clients are to send (see StartAiUpload).
	uploads uploads
	// zenn tells where notes are written as articles of Zenn (see SetZenn).
	zenn zennConfig
}

var _ gennotes.Service = (*Notes)(nil)

// Event types of NoteEvent.
const (
	eventReady     = "ready"
	eventPing      = "ping" // sent on a quiet stream, to tell clients it is alive
	eventCreated   = "created"
	eventUpdated   = "updated"
	eventDeleted   = "deleted"
	eventNotebooks = "notebooks"
	// eventPrivateLost tells of a notebook that was private and is no longer,
	// as files changed outside the API, such as by a sync.
	eventPrivateLost = "private_lost"
)

var errVersionMismatch = errors.New("note was changed since it was read")

// New returns a Notes service.
func New(s *store.Store, ix *index.Index) *Notes {
	return &Notes{
		store:  s,
		index:  ix,
		events: newBroker(),
		now:    func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) },
	}
}

// Close ends all event streams. Call it when shutting down the server so that
// open streams do not block the shutdown.
func (s *Notes) Close() { s.events.close() }

func (s *Notes) List(ctx context.Context, p *gennotes.ListPayload) (*gennotes.NoteList, error) {
	hidden, err := s.hiddenNotebooks(ctx)
	if err != nil {
		return nil, err
	}
	if slices.Contains(hidden, deref(p.Notebook)) {
		return &gennotes.NoteList{Notes: []*gennotes.NoteSummary{}}, nil // as if the notebook were empty
	}
	if p.TrashedNotebook != nil {
		if deref(p.Notebook) != store.Trash {
			return nil, gennotes.MakeBadRequest(errors.New("trashed_notebook needs notebook=trash"))
		}
		sort := deref(p.Sort)
		if sort == "" {
			m, _ := s.store.TrashedNotebookMeta(*p.TrashedNotebook) // a broken settings file gives the default
			sort = m.Sort
		}
		res, total, err := s.index.FilterTrashedNotebook(ctx, deref(p.Q), *p.TrashedNotebook, deref(p.Tag), sort, p.Limit, p.Offset)
		if err != nil {
			return nil, err
		}
		return &gennotes.NoteList{Total: total, Notes: summaries(res, false)}, nil
	}
	sort := deref(p.Sort)
	if nb := deref(p.Notebook); sort == "" && nb != "" {
		m, _ := s.store.NotebookMeta(nb) // a broken settings file gives the default
		sort = m.Sort
	}
	a, err := s.archive(p.Archived)
	if err != nil {
		return nil, err
	}
	exclude := hidden
	if a.Mode == index.ArchiveOnly && deref(p.Notebook) == "" {
		// The notes put in the archive on their own: those of the notebooks
		// there are listed by their notebooks.
		exclude = append(slices.Clone(hidden), a.Notebooks...)
	}
	res, total, err := s.index.Filter(ctx, deref(p.Q), deref(p.Notebook), deref(p.Tag), sort, a, p.Limit, p.Offset, exclude...)
	if err != nil {
		return nil, err
	}
	list := &gennotes.NoteList{Total: total, Notes: s.summaries(res, false, a.Notebooks)}
	// Separators have a place only in the manual order of a notebook.
	if nb := deref(p.Notebook); nb != "" && nb != store.Trash && deref(p.Tag) == "" && (sort == "" || sort == store.SortOrder) {
		if list.Separators, err = s.separatorsOf(ctx, nb, a, deref(p.Q)); err != nil {
			return nil, err
		}
	}
	return list, nil
}

func (s *Notes) Get(ctx context.Context, p *gennotes.GetPayload) (*gennotes.Note, error) {
	n, err := s.store.Load(p.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	// A note the request cannot see is reported as missing, not forbidden, so
	// that AI clients do not learn that it exists.
	if ok, err := s.visible(ctx, n.Notebook); err != nil {
		return nil, err
	} else if !ok {
		return nil, mapErr(store.ErrNotFound)
	}
	res := s.note(n)
	if q := deref(p.Q); strings.TrimSpace(q) != "" {
		title, body := s.index.Highlight(q, n.Title, n.Body)
		if n.IsHTML() {
			// Ranges of the text found in the page do not fall on the
			// HTML of the body.
			body = nil
		}
		res.TitleHighlights, res.BodyHighlights = textRanges(title), textRanges(body)
	}
	return res, nil
}

func (s *Notes) Create(ctx context.Context, p *gennotes.CreatePayload) (*gennotes.Note, error) {
	if err := peopleOnly(ctx); err != nil {
		return nil, err
	}
	return s.create(ctx, p, "", "")
}

// create creates a note; createdBy is store.CreatedByAI for AI clients, and
// bodyFormat the format of the body: empty or store.BodyMarkdown for
// Markdown, or store.BodyHTML.
func (s *Notes) create(ctx context.Context, p *gennotes.CreatePayload, createdBy, bodyFormat string) (*gennotes.Note, error) {
	switch bodyFormat {
	case store.BodyMarkdown:
		bodyFormat = "" // a Markdown note does not write the key
	case "", store.BodyHTML:
	default:
		return nil, gennotes.MakeBadRequest(fmt.Errorf("unknown format of the body %q (markdown, html)", bodyFormat))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	n := &store.Note{
		ID:        deref(p.ID),
		Notebook:  deref(p.Notebook),
		Title:     p.Title,
		Tags:      tags(p.Tags),
		Body:      deref(p.Body),
		CreatedAt: now,
		UpdatedAt: now,
		CreatedBy: createdBy,

		BodyFormat: bodyFormat,
	}
	if n.ID == "" {
		n.ID = store.NewID()
	}
	if n.Notebook == "" {
		n.Notebook = store.Inbox
	}
	if n.Notebook == store.Trash {
		return nil, gennotes.MakeBadRequest(errors.New("cannot create a note in the trash"))
	}
	if err := checkBody(n.Body); err != nil {
		return nil, err
	}
	if err := s.store.Create(n); err != nil {
		return nil, mapErr(err)
	}
	if err := s.reindex(ctx, n); err != nil {
		return nil, err
	}
	s.events.publish(eventCreated, n.ID)
	return s.note(n), nil
}

// maxBody is the largest body a note gets through the API, in bytes: that
// of a Markdown file imported. A body grows with append and edits too, so
// the body is checked as it is to be written, not as sent.
const maxBody = importer.MaxSize

// checkBody fails a body larger than maxBody.
func checkBody(body string) error {
	if len(body) > maxBody {
		return gennotes.MakeBadRequest(fmt.Errorf("the body is larger than %d MB", maxBody>>20))
	}
	return nil
}

func (s *Notes) Update(ctx context.Context, p *gennotes.UpdatePayload) (*gennotes.Note, error) {
	if err := peopleOnly(ctx); err != nil {
		return nil, err
	}
	return s.updateNote(ctx, p)
}

// updateNote updates a note, for people and for AI clients after their checks.
func (s *Notes) updateNote(ctx context.Context, p *gennotes.UpdatePayload) (*gennotes.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.load(p.ID, p.IfMatch)
	if err != nil {
		return nil, err
	}
	to := n.Notebook
	if p.Notebook != nil {
		to = *p.Notebook
	}
	if to == store.Trash && n.Notebook != store.Trash {
		return nil, gennotes.MakeBadRequest(errors.New("use delete to move a note to the trash"))
	}
	edited := p.Title != nil || p.Tags != nil || p.Body != nil
	if p.Title != nil {
		n.Title = *p.Title
	}
	if p.Tags != nil {
		n.Tags = tags(p.Tags)
	}
	if p.Body != nil {
		if err := checkBody(*p.Body); err != nil {
			return nil, err
		}
		n.Body = *p.Body
	}
	if edited {
		n.UpdatedAt = s.now()
	}
	if n.Notebook == store.Trash && to != store.Trash {
		n.TrashedFrom = "" // moving out of the trash restores the note
		edited = true
	}
	if err := s.write(ctx, n, edited, to); err != nil {
		return nil, err
	}
	return s.note(n), nil
}

func (s *Notes) Delete(ctx context.Context, p *gennotes.DeletePayload) error {
	if err := peopleOnly(ctx); err != nil {
		return err
	}
	return s.deleteNote(ctx, p)
}

// deleteNote moves a note to the trash, or deletes it from the trash, for people and for AI clients after their checks.
func (s *Notes) deleteNote(ctx context.Context, p *gennotes.DeletePayload) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.store.Stat(p.ID)
	if err != nil {
		return mapErr(err)
	}
	if f.Notebook != store.Trash {
		n, err := s.load(p.ID, p.IfMatch)
		if err != nil {
			return err
		}
		n.TrashedFrom = n.Notebook
		return s.write(ctx, n, true, store.Trash)
	}
	if p.IfMatch != nil {
		v, err := s.store.Version(p.ID)
		if err != nil {
			return mapErr(err)
		}
		if !store.MatchVersion(*p.IfMatch, v) {
			return gennotes.MakePreconditionFailed(errVersionMismatch)
		}
	}
	if err := s.store.Delete(p.ID); err != nil {
		return mapErr(err)
	}
	if err := s.index.Delete(ctx, p.ID); err != nil {
		return err
	}
	s.forgetHistory(p.ID)
	s.events.publish(eventDeleted, p.ID)
	return nil
}

func (s *Notes) Restore(ctx context.Context, p *gennotes.RestorePayload) (*gennotes.Note, error) {
	if err := peopleOnly(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.load(p.ID, p.IfMatch)
	if err != nil {
		return nil, err
	}
	if n.Notebook != store.Trash {
		return nil, gennotes.MakeBadRequest(errors.New("the note is not in the trash"))
	}
	to := n.TrashedFrom
	if n.TrashedNotebook != "" {
		// A note of a notebook in the trash goes back into that notebook,
		// which is recreated with its settings (above all its kind, so that a
		// private note stays hidden from AI) if it does not exist.
		to = store.RestoredNotebook(n.TrashedNotebook)
		if err := s.ensureNotebookFromTrash(n.TrashedNotebook); err != nil {
			return nil, err
		}
	} else if store.ValidNotebook(to) && to != store.Trash && to != store.Inbox {
		if err := s.ensureNotebookForRestore(to); err != nil {
			return nil, err
		}
	}
	if !store.ValidNotebook(to) || to == store.Trash {
		to = store.Inbox
	}
	n.TrashedFrom = ""
	if err := s.write(ctx, n, true, to); err != nil {
		return nil, err
	}
	return s.note(n), nil
}

// MoveNotes moves notes to a notebook at once. The notes are read first, so
// that none moves when one cannot be read.
func (s *Notes) MoveNotes(ctx context.Context, p *gennotes.MoveNotesPayload) error {
	if err := peopleOnly(ctx); err != nil {
		return err
	}
	if p.Notebook == store.Trash {
		return gennotes.MakeBadRequest(errors.New("use trash_notes to move notes to the trash"))
	}
	if !store.ValidNotebook(p.Notebook) {
		return gennotes.MakeBadRequest(store.ErrInvalidNotebook)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	notes, err := s.loadNotes(p.Ids)
	if err != nil {
		return err
	}
	for _, n := range notes {
		if n.Notebook == p.Notebook {
			continue
		}
		edited := false
		if n.Notebook == store.Trash {
			n.TrashedFrom = "" // moving out of the trash restores the note
			edited = true
		}
		if err := s.write(ctx, n, edited, p.Notebook); err != nil {
			return err
		}
	}
	return nil
}

// TrashNotes moves notes to the trash at once. The notes are read first, so
// that none moves when one cannot be read or is in the trash already.
func (s *Notes) TrashNotes(ctx context.Context, p *gennotes.TrashNotesPayload) error {
	if err := peopleOnly(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	notes, err := s.loadNotes(p.Ids)
	if err != nil {
		return err
	}
	for _, n := range notes {
		if n.Notebook == store.Trash {
			return gennotes.MakeBadRequest(fmt.Errorf("note %s is in the trash already", n.ID))
		}
	}
	for _, n := range notes {
		n.TrashedFrom = n.Notebook
		if err := s.write(ctx, n, true, store.Trash); err != nil {
			return err
		}
	}
	return nil
}

// loadNotes reads the notes, each once. The caller holds s.mu.
func (s *Notes) loadNotes(ids []string) ([]*store.Note, error) {
	var notes []*store.Note
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		n, err := s.store.Load(id)
		if err != nil {
			return nil, mapErr(err)
		}
		notes = append(notes, n)
	}
	return notes, nil
}

// sortStep is the gap between the keys of the manual order that Move leaves
// when it puts a note first or last, or spaces the notes again. Keys of notes
// never moved are their creation times in milliseconds, which are at least a
// second apart unless created in the same second.
const sortStep = 1000

// Move puts a note right after another note of its notebook in the manual
// order, or first. Only the moved note is written, with a key between those of
// its new neighbors, so that a move changes one file in the notes repository.
// When the neighbors leave no room, the notes of the notebook are spaced
// again, which writes them all; this is rare, as keys start seconds apart.
func (s *Notes) Move(ctx context.Context, p *gennotes.MovePayload) (*gennotes.Note, error) {
	if err := peopleOnly(ctx); err != nil {
		return nil, err
	}
	return s.moveNote(ctx, p)
}

// moveNote reorders a note, for people and for AI clients after their checks.
func (s *Notes) moveNote(ctx context.Context, p *gennotes.MovePayload) (*gennotes.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.load(p.ID, nil)
	if err != nil {
		return nil, err
	}
	if n.Notebook == store.Trash {
		return nil, gennotes.MakeBadRequest(errors.New("notes in the trash have no manual order"))
	}
	items, seps, err := s.manualOrder(ctx, n.Notebook)
	if err != nil {
		return nil, err
	}
	items = slices.DeleteFunc(items, func(k index.SortKey) bool { return k.ID == n.ID })
	group, pos, err := placeIn(items, deref(p.After), n.Notebook, n.Pinned)
	if err != nil {
		return nil, err
	}
	if err := s.applyKeys(ctx, n.Notebook, seps, place(group, pos, n.ID, n.SortKey()), false); err != nil {
		return nil, err
	}
	if n, err = s.load(p.ID, nil); err != nil {
		return nil, err
	}
	return s.note(n), nil
}

// manualOrder returns the notes and the separators of notebook nb in the
// manual order, highest first, the pinned notes first, and the separators as
// read.
func (s *Notes) manualOrder(ctx context.Context, nb string) ([]index.SortKey, []store.Separator, error) {
	keys, err := s.index.SortKeys(ctx, nb)
	if err != nil {
		return nil, nil, err
	}
	seps, err := s.store.Separators(nb)
	if err != nil {
		return nil, nil, err
	}
	for _, sep := range seps {
		keys = append(keys, index.SortKey{ID: sep.ID, Key: sep.Order})
	}
	slices.SortStableFunc(keys, func(a, b index.SortKey) int {
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.Key, a.Key); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return keys, seps, nil
}

// afterPos returns the index in items that an item put after the item with
// ID after goes to: 0 for none, first.
func afterPos(items []index.SortKey, after, nb string) (int, error) {
	if after == "" {
		return 0, nil
	}
	i := slices.IndexFunc(items, func(k index.SortKey) bool { return k.ID == after })
	if i < 0 {
		return 0, gennotes.MakeBadRequest(fmt.Errorf("%s is not another note or a separator of notebook %s", after, nb))
	}
	return i + 1, nil
}

// placeIn returns the group of items, which are in the manual order, that an
// item pinned or not goes among, and the index in it of an item put after the
// item with ID after: first in the group for none. The pinned notes are a
// group, first, and the other notes and the separators are the other: an item
// moves only within its group, so that its key is between those of its
// neighbors there.
func placeIn(items []index.SortKey, after, nb string, pinned bool) ([]index.SortKey, int, error) {
	n := 0 // the pinned notes
	for n < len(items) && items[n].Pinned {
		n++
	}
	group, start := items[n:], n
	if pinned {
		group, start = items[:n], 0
	}
	if after == "" {
		return group, 0, nil
	}
	pos, err := afterPos(items, after, nb)
	if err != nil {
		return nil, 0, err
	}
	if pos < start || pos > start+len(group) {
		if pinned {
			return nil, 0, gennotes.MakeBadRequest(errors.New("a pinned note goes only among the pinned notes"))
		}
		return nil, 0, gennotes.MakeBadRequest(errors.New("only pinned notes go among the pinned notes"))
	}
	return group, pos - start, nil
}

// place returns the keys of the manual order to set for item id, now with
// key cur, put at index pos of items, which are highest first and do not hold
// it: one key between those of its new neighbors, or the keys of all of them
// sortStep apart from the highest down when the neighbors leave no room. This
// is rare, as keys start seconds apart.
func place(items []index.SortKey, pos int, id string, cur int64) map[string]int64 {
	if len(items) == 0 {
		return map[string]int64{id: cur} // the only item of the notebook
	}
	if key, ok := keyAt(items, pos); ok {
		return map[string]int64{id: key}
	}
	ids := make([]string, 0, len(items)+1)
	for _, k := range items {
		ids = append(ids, k.ID)
	}
	ids = slices.Insert(ids, pos, id)
	top := max(cur, items[0].Key)
	keys := make(map[string]int64, len(ids))
	for i, id := range ids {
		keys[id] = top - int64(i)*sortStep
	}
	return keys
}

// keyAt returns a key of the manual order for an item put at index pos of
// keys, which are highest first, or false if its neighbors leave no room.
func keyAt(keys []index.SortKey, pos int) (int64, bool) {
	switch {
	case pos == 0:
		return keys[0].Key + sortStep, true
	case pos == len(keys):
		return keys[pos-1].Key - sortStep, true
	}
	upper, lower := keys[pos-1].Key, keys[pos].Key
	if upper-lower < 2 {
		return 0, false
	}
	return lower + (upper-lower)/2, true
}

// applyKeys sets the keys of the manual order of the notes and the
// separators of notebook nb, whose separators are seps: a note is written
// only when its key changes, and the separators once when one of them does,
// or when added is true, as seps holds a separator not in the file yet. The
// caller holds s.mu.
func (s *Notes) applyKeys(ctx context.Context, nb string, seps []store.Separator, keys map[string]int64, added bool) error {
	changed := added
	for i := range seps {
		if key, ok := keys[seps[i].ID]; ok {
			changed = changed || seps[i].Order != key
			seps[i].Order = key
			delete(keys, seps[i].ID)
		}
	}
	ids := slices.Sorted(maps.Keys(keys))
	for _, id := range ids {
		m, err := s.store.Load(id)
		if err != nil {
			return mapErr(err)
		}
		key := keys[id]
		if m.Order != nil && *m.Order == key || m.Order == nil && m.SortKey() == key {
			continue
		}
		m.Order = &key
		if err := s.write(ctx, m, true, m.Notebook); err != nil {
			return err
		}
	}
	if changed {
		return s.saveSeparators(ctx, nb, seps)
	}
	return nil
}

func (s *Notes) Notebooks(ctx context.Context, _ *gennotes.NotebooksPayload) ([]*gennotes.Notebook, error) {
	nbs, err := s.notebooks(ctx)
	if err != nil {
		return nil, err
	}
	hidden, err := s.hiddenNotebooks(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(nbs, func(nb *gennotes.Notebook) bool {
		if !slices.Contains(hidden, nb.ID) {
			return false
		}
		if nb.Kind == store.KindDrop {
			nb.Count = 0 // listed so that AI clients can add notes, but nothing about its notes
			return false
		}
		return true
	}), nil
}

func (s *Notes) Tags(ctx context.Context, p *gennotes.TagsPayload) ([]*gennotes.TagCount, error) {
	hidden, err := s.hiddenNotebooks(ctx)
	if err != nil {
		return nil, err
	}
	if slices.Contains(hidden, deref(p.Notebook)) {
		return []*gennotes.TagCount{}, nil // as if the notebook were empty
	}
	a, err := s.archive(p.Archived)
	if err != nil {
		return nil, err
	}
	res, err := s.index.Tags(ctx, deref(p.Notebook), a, hidden...)
	if err != nil {
		return nil, err
	}
	tags := make([]*gennotes.TagCount, len(res))
	for i, t := range res {
		tags[i] = &gennotes.TagCount{Name: t.Name, Count: t.Count}
	}
	return tags, nil
}

func (s *Notes) SaveNotebook(ctx context.Context, p *gennotes.SaveNotebookPayload) (*gennotes.Notebook, error) {
	if err := peopleOnly(ctx); err != nil {
		return nil, err
	}
	// Making a private notebook visible to AI is an important operation.
	if p.Kind != nil {
		if m, err := s.store.NotebookMeta(p.ID); err == nil && m.Kind == store.KindPrivate && s.kindAfter(p.ID, *p.Kind) != store.KindPrivate {
			if err := requireVerified(ctx); err != nil {
				return nil, err
			}
		}
	}
	return s.saveNotebook(ctx, p)
}

// kindAfter returns the kind in effect that notebook nb gets with kind, as
// save_notebook takes it.
func (s *Notes) kindAfter(nb, kind string) string {
	parent, sub := store.SplitNotebook(nb)
	if sub == "" {
		return storeKind(kind)
	}
	pm, err := s.store.NotebookMeta(parent)
	if err != nil {
		return store.KindPrivate // unknown: as if it stayed hidden
	}
	return store.SubKind(ownKind(kind), pm.Kind)
}

// ownKind returns the own kind of a sub notebook for kind as save_notebook
// takes it: nil for inherit.
func ownKind(kind string) *string {
	if kind == kindInherit {
		return nil
	}
	k := storeKind(kind)
	return &k
}

// saveNotebook saves the settings of a notebook, for people and for AI clients after their checks.
func (s *Notes) saveNotebook(ctx context.Context, p *gennotes.SaveNotebookPayload) (*gennotes.Notebook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reserved := p.ID == store.Inbox || p.ID == store.Trash
	if reserved && p.Order != nil {
		return nil, gennotes.MakeBadRequest(errors.New("the order of inbox and trash cannot be changed"))
	}
	m, err := s.store.NotebookMeta(p.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	if p.Name != nil {
		m.Name = strings.TrimSpace(*p.Name)
	}
	if p.Order != nil {
		m.Order = *p.Order
	}
	if p.Sort != nil {
		m.Sort = *p.Sort
	}
	if p.Kind != nil {
		switch _, sub := store.SplitNotebook(p.ID); {
		case sub != "":
			m.OwnKind = ownKind(*p.Kind)
		case *p.Kind == kindInherit:
			return nil, gennotes.MakeBadRequest(errors.New("only a sub notebook can take the kind of its parent"))
		case reserved && *p.Kind == store.KindCollab:
			return nil, gennotes.MakeBadRequest(errors.New("inbox and trash cannot be of the collab kind"))
		case p.ID == store.Trash && (*p.Kind == store.KindPrivate || *p.Kind == store.KindDrop):
			return nil, gennotes.MakeBadRequest(errors.New("the trash keeps the default kind; it is hidden from AI clients anyway"))
		default:
			m.Kind = storeKind(*p.Kind)
		}
	}
	if p.Archived != nil && (m.ArchivedAt != nil) != *p.Archived {
		if reserved {
			return nil, gennotes.MakeBadRequest(errors.New("the inbox and the trash cannot be put in the archive"))
		}
		m.ArchivedAt = nil
		if *p.Archived {
			now := s.now()
			m.ArchivedAt = &now
		}
	}
	if err := s.store.SaveNotebookMeta(p.ID, m); err != nil {
		return nil, mapErr(err)
	}
	nbs, err := s.notebooks(ctx)
	if err != nil {
		return nil, err
	}
	s.notifyNotebooks(nbs)
	for _, nb := range nbs {
		if nb.ID == p.ID {
			return nb, nil
		}
	}
	return nil, gennotes.MakeNotFound(errors.New("notebook not found"))
}

// CreateNotebook creates a notebook whose ID is derived from its display name
// (see store.NotebookID). A display name already in use is rejected, so that
// notebooks can be told apart.
func (s *Notes) CreateNotebook(ctx context.Context, p *gennotes.CreateNotebookPayload) (*gennotes.Notebook, error) {
	if err := peopleOnly(ctx); err != nil {
		return nil, err
	}
	return s.createNotebook(ctx, p)
}

// createNotebook creates a notebook, for people and for AI clients after their checks.
func (s *Notes) createNotebook(ctx context.Context, p *gennotes.CreateNotebookPayload) (*gennotes.Notebook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := strings.TrimSpace(norm.NFC.String(p.Name))
	if name == "" {
		return nil, gennotes.MakeBadRequest(errors.New("the notebook name is empty"))
	}
	nbs, err := s.notebooks(ctx)
	if err != nil {
		return nil, err
	}
	parent := deref(p.Parent)
	if parent != "" {
		if !store.ValidNotebook(parent+"/x") || !slices.ContainsFunc(nbs, func(nb *gennotes.Notebook) bool { return nb.ID == parent }) {
			if store.ValidNotebook(parent + "/x") {
				return nil, gennotes.MakeNotFound(fmt.Errorf("notebook %s not found", parent))
			}
			return nil, gennotes.MakeBadRequest(fmt.Errorf("notebook %s cannot hold sub notebooks: only notebooks other than the inbox and the trash can, one level deep", parent))
		}
	}
	// A notebook hidden from the request does not block its name, so that AI
	// clients do not learn the names of private notebooks. Drop notebooks are
	// listed for them, so their names do.
	hidden, err := s.hiddenNotebooks(ctx)
	if err != nil {
		return nil, err
	}
	// Names and IDs are told apart among the notebooks of the same parent.
	// For AI clients, the IDs of notebooks in the trash stay taken too, so
	// that a notebook they make never takes in the notes restored to one of
	// them. People may reuse such an ID on purpose.
	taken := map[string]bool{store.Inbox: true, store.Trash: true}
	if !fromPerson(ctx) {
		trashed, err := s.store.TrashedNotebooks()
		if err != nil {
			return nil, err
		}
		for _, id := range trashed {
			taken[store.RestoredNotebook(id)] = true
		}
	}
	order := 0
	for _, nb := range nbs {
		taken[nb.ID] = true
		if deref(nb.Parent) != parent {
			continue
		}
		if strings.EqualFold(norm.NFC.String(nb.Name), name) && (!slices.Contains(hidden, nb.ID) || nb.Kind == store.KindDrop) {
			return nil, gennotes.MakeAlreadyExists(fmt.Errorf("notebook %q already exists (%s)", nb.Name, nb.ID))
		}
		if !nb.Reserved {
			order = max(order, nb.Order)
		}
	}
	prefix := ""
	if parent != "" {
		prefix = parent + "/"
	}
	base := store.NotebookID(name)
	if !fromPerson(ctx) {
		// For AI clients the ID always has a random part, so that whether it
		// had to avoid the ID of a notebook hidden from them cannot be told.
		base = store.RandomNotebookID(base)
	}
	id := prefix + store.UniqueNotebookID(base, func(id string) bool { return taken[prefix+id] })
	m := store.NotebookMeta{Name: name, Order: order + 10, Kind: storeKind(p.Kind)} // after the others by default
	if p.Order != nil {
		m.Order = *p.Order
	}
	if err := s.store.SaveNotebookMeta(id, m); err != nil {
		return nil, mapErr(err)
	}
	if nbs, err = s.notebooks(ctx); err != nil {
		return nil, err
	}
	s.notifyNotebooks(nbs)
	for _, nb := range nbs {
		if nb.ID == id {
			return nb, nil
		}
	}
	return nil, gennotes.MakeNotFound(errors.New("notebook not found"))
}

// MoveNotebook moves a notebook into another notebook, as a sub notebook, or
// a sub notebook to the top or into another notebook. It goes after the
// notebooks already there. A sub notebook without a kind of its own takes the
// kind of its parent, so moving a private notebook may make it visible to AI,
// which is an important operation, as with SaveNotebook.
func (s *Notes) MoveNotebook(ctx context.Context, p *gennotes.MoveNotebookPayload) (*gennotes.Notebook, error) {
	if err := peopleOnly(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	nbs, err := s.notebooks(ctx)
	if err != nil {
		return nil, err
	}
	find := func(id string) *gennotes.Notebook {
		for _, nb := range nbs {
			if nb.ID == id {
				return nb
			}
		}
		return nil
	}
	cur := find(p.ID)
	if cur == nil {
		return nil, gennotes.MakeNotFound(fmt.Errorf("notebook %s not found", p.ID))
	}
	if cur.Reserved {
		return nil, gennotes.MakeBadRequest(store.ErrReserved)
	}
	parent, kind := deref(p.Parent), cur.Kind
	if parent != "" {
		pn := find(parent)
		if pn == nil {
			return nil, gennotes.MakeNotFound(fmt.Errorf("notebook %s not found", parent))
		}
		if pn.Reserved || pn.Parent != nil || pn.ID == cur.ID {
			return nil, gennotes.MakeBadRequest(fmt.Errorf("notebook %s cannot hold sub notebooks: only notebooks other than the inbox and the trash can, one level deep", parent))
		}
		switch {
		case cur.Parent == nil:
			kind = store.SubKind(&cur.Kind, pn.Kind) // it keeps its kind as its own
		case cur.OwnKind != nil:
			kind = store.SubKind(ptr(storeKind(*cur.OwnKind)), pn.Kind)
		default:
			kind = pn.Kind
		}
	}
	to := store.MovedNotebook(cur.ID, parent)
	if to == cur.ID {
		return cur, nil
	}
	// Names are told apart among the notebooks of the same parent.
	order := 0
	for _, nb := range nbs {
		if deref(nb.Parent) != parent || nb.ID == cur.ID {
			continue
		}
		if strings.EqualFold(norm.NFC.String(nb.Name), norm.NFC.String(cur.Name)) {
			return nil, gennotes.MakeAlreadyExists(fmt.Errorf("notebook %q already exists (%s)", nb.Name, nb.ID))
		}
		if !nb.Reserved {
			order = max(order, nb.Order)
		}
	}
	if cur.Kind == store.KindPrivate && kind != store.KindPrivate {
		if err := requireVerified(ctx); err != nil {
			return nil, err
		}
	}
	id, err := s.store.MoveNotebook(cur.ID, parent)
	if err != nil {
		return nil, mapErr(err)
	}
	m, err := s.store.NotebookMeta(id)
	if err != nil {
		return nil, err
	}
	m.Order = order + 10
	if err := s.store.SaveNotebookMeta(id, m); err != nil {
		return nil, err
	}
	if _, err := s.sync(ctx); err != nil {
		return nil, err
	}
	nbs, err = s.notebooks(ctx)
	if err != nil {
		return nil, err
	}
	for _, nb := range nbs {
		if nb.ID == id {
			return nb, nil
		}
	}
	return nil, gennotes.MakeNotFound(errors.New("notebook not found"))
}

// DeleteNotebook moves a notebook with its notes and settings into the trash,
// and returns its ID there.
func (s *Notes) DeleteNotebook(ctx context.Context, p *gennotes.DeleteNotebookPayload) (*gennotes.DeleteNotebookResult, error) {
	if err := peopleOnly(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.store.TrashNotebook(p.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	if _, err := s.sync(ctx); err != nil {
		return nil, err
	}
	return &gennotes.DeleteNotebookResult{ID: id}, nil
}

// TrashedNotebooks lists the notebooks in the trash. AI clients cannot see
// the trash.
func (s *Notes) TrashedNotebooks(ctx context.Context, _ *gennotes.TrashedNotebooksPayload) ([]*gennotes.TrashedNotebook, error) {
	res := []*gennotes.TrashedNotebook{}
	if !fromPerson(ctx) {
		return res, nil
	}
	ids, err := s.store.TrashedNotebooks()
	if err != nil {
		return nil, err
	}
	counts, err := s.index.TrashedNotebookCounts(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		m, err := s.store.TrashedNotebookMeta(id)
		if err != nil {
			m = store.NotebookMeta{}
		}
		nb := &gennotes.TrashedNotebook{ID: id, Name: cmp.Or(m.Name, store.NotebookName(id)), Kind: apiKind(m.Kind), Count: counts[id]}
		if parent, sub := store.SplitNotebook(id); sub != "" {
			nb.Parent = &parent
		}
		res = append(res, nb)
	}
	return res, nil
}

// RestoreNotebook moves a notebook out of the trash with its notes.
func (s *Notes) RestoreNotebook(ctx context.Context, p *gennotes.RestoreNotebookPayload) (*gennotes.Notebook, error) {
	if err := peopleOnly(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	name, err := s.restoredName(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	id, err := s.store.RestoreNotebook(p.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	if name != "" {
		m, err := s.store.NotebookMeta(id)
		if err != nil {
			return nil, err
		}
		m.Name = name
		if err := s.store.SaveNotebookMeta(id, m); err != nil {
			return nil, err
		}
	}
	if _, err := s.sync(ctx); err != nil {
		return nil, err
	}
	nbs, err := s.notebooks(ctx)
	if err != nil {
		return nil, err
	}
	for _, nb := range nbs {
		if nb.ID == id {
			return nb, nil
		}
	}
	return nil, gennotes.MakeNotFound(errors.New("notebook not found"))
}

// restoredName returns the name that notebook id in the trash takes when it
// goes back, as names are told apart among the notebooks of a parent: its
// own, or with the first number free, as "Plans (2)", next to a notebook
// with that name; "" to keep its own. Its ID may be taken too: it then gets
// another (see store.RestoreNotebook).
func (s *Notes) restoredName(ctx context.Context, id string) (string, error) {
	trashed, err := s.store.TrashedNotebooks()
	if err != nil {
		return "", err
	}
	if !slices.Contains(trashed, id) {
		return "", nil // the store tells it is not there
	}
	m, err := s.store.TrashedNotebookMeta(id)
	if err != nil {
		return "", mapErr(err)
	}
	to := store.RestoredNotebook(id)
	name := m.Name
	if name == "" {
		name = store.NotebookName(to)
	}
	parent, sub := store.SplitNotebook(to)
	if sub == "" {
		parent = ""
	}
	nbs, err := s.notebooks(ctx)
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, nb := range nbs {
		if deref(nb.Parent) == parent {
			taken[strings.ToLower(norm.NFC.String(nb.Name))] = true
		}
	}
	key := func(name string) string { return strings.ToLower(norm.NFC.String(name)) }
	if !taken[key(name)] {
		return "", nil
	}
	for i := 2; ; i++ {
		if c := fmt.Sprintf("%s (%d)", name, i); !taken[key(c)] {
			return c, nil
		}
	}
}

// DeleteTrashedNotebook permanently deletes a notebook in the trash with its
// notes.
func (s *Notes) DeleteTrashedNotebook(ctx context.Context, p *gennotes.DeleteTrashedNotebookPayload) error {
	if err := peopleOnly(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.DeleteTrashedNotebook(p.ID); err != nil {
		return mapErr(err)
	}
	_, err := s.sync(ctx)
	return err
}

// EmptyTrash permanently deletes everything in the trash. The sync after it
// drops the notes from the index, tells the clients and forgets their
// history, as for notes deleted elsewhere.
func (s *Notes) EmptyTrash(ctx context.Context, _ *gennotes.EmptyTrashPayload) error {
	if err := peopleOnly(ctx); err != nil {
		return err
	}
	if err := requireVerified(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.EmptyTrash(); err != nil {
		return err
	}
	_, err := s.sync(ctx)
	return err
}

// ensureNotebookFromTrash makes sure the notebook that notebook id in the
// trash goes back to exists, for a note restored from id: it is recreated
// with the settings kept in the trash, and an existing notebook must have the
// same kind, so that a note never becomes visible to AI clients by being
// restored. A sub notebook is recreated only in its parent, whose kind it
// takes. The caller holds s.mu.
func (s *Notes) ensureNotebookFromTrash(id string) error {
	trashed, err := s.store.TrashedNotebookMeta(id)
	if err != nil {
		return mapErr(err)
	}
	all, err := s.store.Notebooks()
	if err != nil {
		return err
	}
	nb := store.RestoredNotebook(id)
	if !slices.Contains(all, nb) {
		if parent, sub := store.SplitNotebook(nb); sub != "" {
			if !slices.Contains(all, parent) {
				return mapErr(fmt.Errorf("%w: %s", store.ErrNoParent, parent))
			}
			pm, err := s.store.NotebookMeta(parent)
			if err != nil {
				return err
			}
			if store.SubKind(trashed.OwnKind, pm.Kind) != trashed.Kind {
				return gennotes.MakeBadRequest(fmt.Errorf("notebook %s has the kind %s, but the note comes from a sub notebook of the kind %s; change the kind back before restoring the note", parent, apiKind(pm.Kind), apiKind(trashed.Kind)))
			}
		}
		return mapErr(s.store.SaveNotebookMeta(nb, trashed))
	}
	cur, err := s.store.NotebookMeta(nb)
	if err != nil {
		return err
	}
	if cur.Kind != trashed.Kind {
		return gennotes.MakeBadRequest(fmt.Errorf("notebook %s exists with the kind %s, but the note comes from a notebook of the kind %s; restore the whole notebook from the trash instead, which goes back next to it", nb, apiKind(cur.Kind), apiKind(trashed.Kind)))
	}
	return nil
}

// ensureNotebookForRestore makes sure notebook nb, the notebook a note deleted
// on its own came from, can take the note back without showing it to more
// readers than before. The kind of that notebook when the note was deleted is
// not kept, so a notebook that is gone is not recreated with the default kind,
// which AI clients can read: one in the trash must be restored first (another
// notebook may hold its ID meanwhile), and one deleted for good comes back
// private, which people can change afterwards.
func (s *Notes) ensureNotebookForRestore(nb string) error {
	all, err := s.store.Notebooks()
	if err != nil {
		return err
	}
	if slices.Contains(all, nb) {
		return nil
	}
	parent, sub := store.SplitNotebook(nb)
	trashed, err := s.store.TrashedNotebooks()
	if err != nil {
		return err
	}
	for _, id := range trashed {
		if r := store.RestoredNotebook(id); r == nb || (sub != "" && r == parent) {
			return gennotes.MakeBadRequest(fmt.Errorf("notebook %s is in the trash; restore it first", r))
		}
	}
	private := store.KindPrivate
	if sub == "" {
		return mapErr(s.store.SaveNotebookMeta(nb, store.NotebookMeta{Kind: private}))
	}
	if !slices.Contains(all, parent) {
		if err := s.store.SaveNotebookMeta(parent, store.NotebookMeta{Kind: private}); err != nil {
			return mapErr(err)
		}
		return mapErr(s.store.SaveNotebookMeta(nb, store.NotebookMeta{}))
	}
	return mapErr(s.store.SaveNotebookMeta(nb, store.NotebookMeta{OwnKind: &private}))
}

// Notebook kinds in the API; store.NotebookMeta keeps "" for the default.
// kindInherit makes a sub notebook take the kind of its parent again.
const (
	kindDefault = "default"
	kindInherit = "inherit"
)

func storeKind(kind string) string {
	switch kind {
	case store.KindCollab, store.KindDrop, store.KindPrivate:
		return kind
	}
	return ""
}

func apiKind(kind string) string {
	switch kind {
	case store.KindCollab, store.KindDrop, store.KindPrivate:
		return kind
	}
	return kindDefault
}

// CreateAiNotebook creates a new notebook of the collab kind for an AI client,
// or a sub notebook in one, which takes its kind. AI clients cannot turn
// existing notebooks into collab notebooks.
func (s *Notes) CreateAiNotebook(ctx context.Context, p *gennotes.CreateAiNotebookPayload) (*gennotes.Notebook, error) {
	if p.Parent != nil {
		if ok, err := s.listed(ctx, *p.Parent); err != nil {
			return nil, err
		} else if all, err := s.store.Notebooks(); err != nil {
			return nil, err
		} else if !ok || !slices.Contains(all, *p.Parent) {
			return nil, gennotes.MakeNotFound(fmt.Errorf("notebook %s not found", *p.Parent))
		}
		if _, sub := store.SplitNotebook(*p.Parent); sub != "" {
			return nil, gennotes.MakeBadRequest(fmt.Errorf("notebook %s is a sub notebook, which cannot hold sub notebooks", *p.Parent))
		}
		if err := s.requireAINotebook(*p.Parent); err != nil {
			return nil, err
		}
	}
	return s.createNotebook(ctx, &gennotes.CreateNotebookPayload{Name: p.Name, Kind: store.KindCollab, Parent: p.Parent})
}

// RenameAiNotebook changes the display name of a notebook of the collab kind
// for an AI client. Its ID stays as it is. AI clients may rewrite and delete
// the notes of such a notebook anyway, so the name gives them no more.
func (s *Notes) RenameAiNotebook(ctx context.Context, p *gennotes.RenameAiNotebookPayload) (*gennotes.Notebook, error) {
	ok, err := s.listed(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	all, err := s.store.Notebooks()
	if err != nil {
		return nil, err
	}
	if !ok || !slices.Contains(all, p.ID) {
		return nil, gennotes.MakeNotFound(fmt.Errorf("notebook %s not found", p.ID))
	}
	if err := s.requireAINotebook(p.ID); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(norm.NFC.String(p.Name))
	if name == "" {
		return nil, gennotes.MakeBadRequest(errors.New("the notebook name is empty"))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	nbs, err := s.notebooks(ctx)
	if err != nil {
		return nil, err
	}
	// As in createNotebook, a notebook hidden from the client does not block
	// the name, so that AI clients do not learn the names of private notebooks.
	hidden, err := s.hiddenNotebooks(ctx)
	if err != nil {
		return nil, err
	}
	parent, sub := store.SplitNotebook(p.ID)
	if sub == "" {
		parent = ""
	}
	for _, nb := range nbs {
		if nb.ID == p.ID || deref(nb.Parent) != parent {
			continue
		}
		if strings.EqualFold(norm.NFC.String(nb.Name), name) && (!slices.Contains(hidden, nb.ID) || nb.Kind == store.KindDrop) {
			return nil, gennotes.MakeAlreadyExists(fmt.Errorf("notebook %q already exists (%s)", nb.Name, nb.ID))
		}
	}
	m, err := s.store.NotebookMeta(p.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	if m.Name != name {
		m.Name = name
		if err := s.store.SaveNotebookMeta(p.ID, m); err != nil {
			return nil, mapErr(err)
		}
		if nbs, err = s.notebooks(ctx); err != nil {
			return nil, err
		}
		s.notifyNotebooks(nbs)
	}
	for _, nb := range nbs {
		if nb.ID == p.ID {
			return nb, nil
		}
	}
	return nil, gennotes.MakeNotFound(errors.New("notebook not found"))
}

// MakeNotebookPrivate hides a notebook from AI clients. They may do it to any
// notebook in their notebook list, since it only takes access away from them;
// only people can undo it.
func (s *Notes) MakeNotebookPrivate(ctx context.Context, p *gennotes.MakeNotebookPrivatePayload) error {
	ok, err := s.listed(ctx, p.ID)
	if err != nil {
		return err
	}
	all, err := s.store.Notebooks()
	if err != nil {
		return err
	}
	if !ok || !slices.Contains(all, p.ID) {
		return gennotes.MakeNotFound(fmt.Errorf("notebook %s not found", p.ID))
	}
	if p.ID == store.Trash {
		return gennotes.MakeBadRequest(errors.New("the trash keeps the default kind; it is hidden from AI clients anyway"))
	}
	kind := store.KindPrivate
	_, err = s.saveNotebook(ctx, &gennotes.SaveNotebookPayload{ID: p.ID, Kind: &kind})
	return err
}

// requireAINotebook returns forbidden unless nb is a notebook of the collab kind,
// the only notebooks whose notes AI clients may write.
func (s *Notes) requireAINotebook(nb string) error {
	return s.requireKind(nb, store.KindCollab)
}

// requireKind returns forbidden unless nb is a notebook of one of the kinds.
func (s *Notes) requireKind(nb string, kinds ...string) error {
	if !store.ValidNotebook(nb) {
		return gennotes.MakeBadRequest(store.ErrInvalidNotebook)
	}
	m, err := s.store.NotebookMeta(nb)
	if err != nil {
		return err
	}
	// The kind is read from the notebook's _notebook.yaml, so a missing
	// notebook is of the default kind too.
	if !slices.Contains(kinds, m.Kind) {
		return gennotes.MakeForbidden(fmt.Errorf("notebook %s is not shared with AI: AI clients may only write notes in notebooks of the collab kind, or add them to notebooks of the drop kind", nb))
	}
	return nil
}

// CreateAiNote creates a note for an AI client, marked as created by AI, in a
// notebook of the collab or drop kind. The ID is always random: a chosen ID
// that is taken would tell AI clients that a note they cannot see exists, in
// a private or drop notebook or in the trash.
func (s *Notes) CreateAiNote(ctx context.Context, p *gennotes.CreateAiNotePayload) (*gennotes.Note, error) {
	if err := s.requireKind(p.Notebook, store.KindCollab, store.KindDrop); err != nil {
		return nil, err
	}
	res, err := s.create(ctx, &gennotes.CreatePayload{Notebook: &p.Notebook, Title: p.Title, Tags: p.Tags, Body: p.Body}, store.CreatedByAI, deref(p.BodyFormat))
	if err != nil {
		return nil, err
	}
	res.Body = "" // the client sent it, so it is left out of the result
	return res, nil
}

// UpdateAiNote updates a note for an AI client. The note must be in a notebook
// of the collab kind and may only move to another one, and the version must match.
func (s *Notes) UpdateAiNote(ctx context.Context, p *gennotes.UpdateAiNotePayload) (*gennotes.Note, error) {
	n, err := s.Get(ctx, &gennotes.GetPayload{ID: p.ID})
	if err != nil {
		return nil, err
	}
	if err := s.requireAINotebook(n.Notebook); err != nil {
		return nil, err
	}
	if p.Notebook != nil && *p.Notebook != n.Notebook {
		if err := s.requireAINotebook(*p.Notebook); err != nil {
			return nil, err
		}
	}
	body := p.Body
	// An empty list of edits is none, as MCP clients may send one.
	if p.Append != nil || len(p.Edits) > 0 {
		if body != nil {
			return nil, gennotes.MakeBadRequest(errors.New("give body alone, or append and edits without body"))
		}
		// The body is changed from the version the client read, which the
		// update checks again.
		if !store.MatchVersion(p.Version, n.Version) {
			return nil, gennotes.MakePreconditionFailed(errVersionMismatch)
		}
		b, err := changedBody(n.Body, p.Append, p.Edits)
		if err != nil {
			return nil, gennotes.MakeBadRequest(err)
		}
		body = &b
	}
	res := n
	if p.Notebook != nil || p.Title != nil || p.Tags != nil || body != nil {
		if res, err = s.updateNote(ctx, &gennotes.UpdatePayload{ID: p.ID, Notebook: p.Notebook, Title: p.Title, Tags: p.Tags, Body: body, IfMatch: &p.Version}); err != nil {
			return nil, err
		}
	} else if !store.MatchVersion(p.Version, n.Version) {
		return nil, gennotes.MakePreconditionFailed(errVersionMismatch)
	}
	// The marks, the pin and the archive go last, as the content may have
	// changed the version they were checked against.
	if p.Marks != nil {
		if res, err = s.setMarks(ctx, p.ID, p.Marks); err != nil {
			return nil, err
		}
	}
	if p.Pinned != nil {
		if res, err = s.setPinned(ctx, p.ID, *p.Pinned); err != nil {
			return nil, err
		}
	}
	if p.Archived != nil {
		if res, err = s.archiveNote(ctx, p.ID, *p.Archived); err != nil {
			return nil, err
		}
	}
	if p.Brief != nil && *p.Brief {
		res.Body = "" // the client asked to leave it out, as for a long note
	}
	return res, nil
}

// changedBody returns body with text appended, or with the edits applied in
// order, all or none: the old text of each must appear exactly once in the
// body as the edits before it left it.
func changedBody(body string, appended *string, edits []*gennotes.NoteEdit) (string, error) {
	for i, e := range edits {
		switch c := strings.Count(body, e.Old); c {
		case 1:
			body = strings.Replace(body, e.Old, e.New, 1)
		case 0:
			return "", fmt.Errorf("edit %d: the old text does not appear in the body; nothing was changed", i+1)
		default:
			return "", fmt.Errorf("edit %d: the old text appears %d times in the body; give more of the text around it; nothing was changed", i+1, c)
		}
	}
	if appended != nil {
		if body != "" && !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
		body += *appended
	}
	return body, nil
}

// DeleteAiNote moves a note in a notebook of the collab kind to the trash for an AI
// client, if the version matches. People can restore it from the trash.
func (s *Notes) DeleteAiNote(ctx context.Context, p *gennotes.DeleteAiNotePayload) error {
	n, err := s.Get(ctx, &gennotes.GetPayload{ID: p.ID})
	if err != nil {
		return err
	}
	if err := s.requireAINotebook(n.Notebook); err != nil {
		return err
	}
	return s.deleteNote(ctx, &gennotes.DeletePayload{ID: p.ID, IfMatch: &p.Version})
}

// MoveAiNote reorders a note in a notebook of the collab kind for an AI
// client, as Move does. Notes hidden from AI clients are not found, and notes
// of other kinds are forbidden, so that AI clients do not rearrange the notes
// of people. No version is needed: only the order of the note changes, on
// the note as read when it is written.
func (s *Notes) MoveAiNote(ctx context.Context, p *gennotes.MoveAiNotePayload) (*gennotes.Note, error) {
	n, err := s.Get(ctx, &gennotes.GetPayload{ID: p.ID})
	if err != nil {
		return nil, err
	}
	if err := s.requireAINotebook(n.Notebook); err != nil {
		return nil, err
	}
	res, err := s.moveNote(ctx, &gennotes.MovePayload{ID: p.ID, After: p.After})
	if err != nil {
		return nil, err
	}
	res.Body = "" // a move does not change the body, so it is left out of the result
	return res, nil
}

// notebooks lists the notebooks: inbox first, then the others by order, name
// and ID, each followed by its sub notebooks in the same order, and trash
// last.
func (s *Notes) notebooks(ctx context.Context) ([]*gennotes.Notebook, error) {
	ids, err := s.store.Notebooks()
	if err != nil {
		return nil, err
	}
	counts, err := s.index.Counts(ctx)
	if err != nil {
		return nil, err
	}
	archived, err := s.archivedNotebooks()
	if err != nil {
		return nil, err
	}
	var inbox, trash *gennotes.Notebook
	var others []*gennotes.Notebook
	subs := map[string][]*gennotes.Notebook{}
	for _, id := range ids {
		m, err := s.store.NotebookMeta(id)
		if err != nil {
			m = store.NotebookMeta{Kind: store.DefaultKind(id)} // a broken settings file falls back to the defaults
		}
		nb := &gennotes.Notebook{ID: id, Name: m.Name, Order: m.Order, Count: counts[id].Notes, ArchivedCount: counts[id].Archived, Kind: apiKind(m.Kind), Sort: cmp.Or(m.Sort, store.SortOrder)}
		if m.ArchivedAt != nil && id != store.Inbox && id != store.Trash {
			nb.ArchivedAt = ptr(store.FormatTime(*m.ArchivedAt))
		}
		if slices.Contains(archived, id) {
			nb.Archived = ptr(true)
		}
		if parent, sub := store.SplitNotebook(id); sub != "" {
			nb.Parent = &parent
			if m.OwnKind != nil {
				nb.OwnKind = ptr(apiKind(*m.OwnKind))
			}
			if nb.Name == "" {
				nb.Name = store.NotebookName(id)
			}
			subs[parent] = append(subs[parent], nb)
			continue
		}
		switch id {
		case store.Inbox:
			nb.Reserved, nb.Order, inbox = true, 0, nb
			if nb.Name == "" {
				nb.Name = "Inbox"
			}
		case store.Trash:
			nb.Reserved, nb.Order, trash = true, 0, nb
			if nb.Name == "" {
				nb.Name = "Trash"
			}
		default:
			if nb.Name == "" {
				nb.Name = store.NotebookName(id) // the decoded name of a Punycode ID
			}
			others = append(others, nb)
		}
	}
	byOrder := func(a, b *gennotes.Notebook) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	}
	slices.SortFunc(others, byOrder)
	res := make([]*gennotes.Notebook, 0, len(ids))
	if inbox != nil {
		res = append(res, inbox)
	}
	for _, nb := range others {
		res = append(res, nb)
		slices.SortFunc(subs[nb.ID], byOrder)
		res = append(res, subs[nb.ID]...)
	}
	if trash != nil {
		res = append(res, trash)
	}
	return res, nil
}

// notifyNotebooks publishes a notebooks event when the notebook list, names,
// order or separators differ from the last known state. The first call only records it.
func (s *Notes) notifyNotebooks(nbs []*gennotes.Notebook) {
	var b strings.Builder
	for _, nb := range nbs {
		fmt.Fprintf(&b, "%s\x00%s\x00%d\x00%s\x00%s\n", nb.ID, nb.Name, nb.Order, nb.Kind, nb.Sort)
	}
	trashed, _ := s.store.TrashedNotebooks()
	fmt.Fprintf(&b, "trash\x00%s\n", strings.Join(trashed, "\x00"))
	b.WriteString(s.separatorsState(nbs))
	state := b.String()
	if s.nbState != "" && state != s.nbState {
		s.events.publishAll(eventNotebooks)
	}
	s.nbState = state
	s.private = map[string]bool{}
	for _, nb := range nbs {
		if nb.Kind == store.KindPrivate {
			s.private[nb.ID] = true
		}
	}
}

// privateLost returns the notebooks of nbs that were private when the list
// was last told (notifyNotebooks) and are no longer. Changes through the API
// tell the list as they make them, so these are changes from outside, such
// as a sync that changed _notebook.yaml. A notebook gone, or with another
// ID, is none of them.
func (s *Notes) privateLost(nbs []*gennotes.Notebook) []string {
	var lost []string
	for _, nb := range nbs {
		if s.private[nb.ID] && nb.Kind != store.KindPrivate {
			lost = append(lost, nb.ID)
		}
	}
	return lost
}

func (s *Notes) Search(ctx context.Context, p *gennotes.SearchPayload) (*gennotes.SearchResult, error) {
	hidden, err := s.hiddenNotebooks(ctx)
	if err != nil {
		return nil, err
	}
	if slices.Contains(hidden, deref(p.Notebook)) {
		return &gennotes.SearchResult{Mode: string(s.index.Mode()), Total: 0, Notes: []*gennotes.NoteSummary{}}, nil
	}
	a, err := s.archive(p.Archived)
	if err != nil {
		return nil, err
	}
	res, total, err := s.index.Search(ctx, p.Q, deref(p.Notebook), deref(p.Tag), a, p.Limit, hidden...)
	if err != nil {
		return nil, err
	}
	r := &gennotes.SearchResult{Mode: string(s.index.Mode()), Total: total, Notes: s.summaries(res, true, a.Notebooks)}
	// What the search left out in the archive, so that the caller knows it
	// is there: people see a link to it, and AI clients that it may answer.
	if a.Mode == index.ArchiveExclude && !index.ParseQuery(p.Q).InArchive {
		only := a
		only.Mode = index.ArchiveOnly
		_, n, err := s.index.Search(ctx, p.Q, deref(p.Notebook), deref(p.Tag), only, 0, hidden...)
		if err != nil {
			return nil, err
		}
		r.ArchivedTotal = &n
	}
	// What the notebook or the tag left out, so that a search finding
	// nothing there tells that it finds notes elsewhere.
	if deref(p.Notebook) != "" || deref(p.Tag) != "" {
		_, n, err := s.index.Search(ctx, p.Q, "", "", a, 0, hidden...)
		if err != nil {
			return nil, err
		}
		r.EverywhereTotal = &n
	}
	return r, nil
}

func (s *Notes) Sync(ctx context.Context, _ *gennotes.SyncPayload) (*gennotes.SyncResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sync(ctx)
}

// sync updates the index from the files and notifies subscribers. The caller
// holds s.mu.
func (s *Notes) sync(ctx context.Context) (*gennotes.SyncResult, error) {
	// Take in the copies of notes left by file sync services first.
	repairs, err := s.store.Repair()
	for _, r := range repairs {
		if r.Note == "" {
			slog.Info("removed a copy of a note, the same as the note", "file", r.Path)
		} else {
			slog.Info("made a note of a copy left by file sync", "file", r.Path, "note", r.Note)
		}
	}
	if err != nil {
		slog.Warn("cannot repair the copies of notes", "error", err)
	}
	r, err := s.index.Sync(ctx, s.store)
	if err != nil {
		return nil, err
	}
	s.events.publish(eventCreated, r.Added...)
	s.events.publish(eventUpdated, r.Updated...)
	s.events.publish(eventDeleted, r.Removed...)
	s.forgetHistory(r.Removed...) // deleted for good, here or elsewhere
	if nbs, err := s.notebooks(ctx); err == nil {
		lost := s.privateLost(nbs)
		s.notifyNotebooks(nbs) // picks up edits of _notebook.yaml and new or removed notebooks
		for _, nb := range lost {
			slog.Warn("a notebook is no longer private, as its files changed outside", "notebook", nb)
		}
		s.events.publishNotebooks(eventPrivateLost, lost...)
	}
	return &gennotes.SyncResult{Added: len(r.Added), Updated: len(r.Updated), Removed: len(r.Removed), Errors: r.Errors}, nil
}

// load reads a note and checks ifMatch against its version.
func (s *Notes) load(id string, ifMatch *string) (*store.Note, error) {
	n, err := s.store.Load(id)
	if err != nil {
		return nil, mapErr(err)
	}
	if ifMatch != nil && !store.MatchVersion(*ifMatch, n.Version) {
		return nil, gennotes.MakePreconditionFailed(errVersionMismatch)
	}
	return n, nil
}

// write saves n if edited, moves it to the notebook to, updates the index and
// notifies subscribers.
func (s *Notes) write(ctx context.Context, n *store.Note, edited bool, to string) error {
	// A note coming into the inbox leaves the archive, and so does one going
	// out of it with archived_at that the inbox did not take (see
	// store.Note.InArchive).
	if n.ArchivedAt != nil && (to == store.Inbox || n.Notebook == store.Inbox) {
		n.ArchivedAt, edited = nil, true
	}
	if edited {
		if err := s.store.Save(n); err != nil {
			return mapErr(err)
		}
	}
	if to != n.Notebook {
		if err := s.store.Move(n.ID, to); err != nil {
			return mapErr(err)
		}
		n.Notebook, n.TrashedNotebook = to, "" // out of any notebook in the trash
	}
	if err := s.reindex(ctx, n); err != nil {
		return err
	}
	s.events.publish(eventUpdated, n.ID)
	return nil
}

func (s *Notes) reindex(ctx context.Context, n *store.Note) error {
	f, err := s.store.Stat(n.ID)
	if err != nil {
		return err
	}
	return s.index.Upsert(ctx, n, f)
}

func mapErr(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrInvalidID):
		return gennotes.MakeNotFound(err)
	case errors.Is(err, store.ErrExists):
		return gennotes.MakeAlreadyExists(err)
	case errors.Is(err, store.ErrNotebookExists):
		return gennotes.MakeAlreadyExists(err)
	case errors.Is(err, store.ErrInvalidNotebook), errors.Is(err, store.ErrDuplicate), errors.Is(err, store.ErrReserved), errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrNoParent), errors.Is(err, store.ErrHasSubs):
		return gennotes.MakeBadRequest(err)
	}
	return err
}

func toNote(n *store.Note) *gennotes.Note {
	res := &gennotes.Note{
		ID:        n.ID,
		Notebook:  n.Notebook,
		Title:     n.Title,
		Tags:      tags(n.Tags),
		Body:      n.Body,
		CreatedAt: store.FormatTime(n.CreatedAt),
		UpdatedAt: store.FormatTime(n.UpdatedAt),
		Version:   n.Version,
	}
	sum := sha256.Sum256([]byte(n.Body))
	res.BodyBytes = ptr(len(n.Body))
	res.BodySha256 = ptr(hex.EncodeToString(sum[:]))
	if n.TrashedFrom != "" {
		res.TrashedFrom = &n.TrashedFrom
	}
	if n.TrashedNotebook != "" {
		res.TrashedNotebook = &n.TrashedNotebook
	}
	res.CreatedBy = createdBy(n.CreatedBy)
	if n.BodyFormat != "" {
		res.BodyFormat = &n.BodyFormat
	}
	res.Marks = store.CleanMarks(n.Marks)
	if n.Pinned {
		res.Pinned = ptr(true)
	}
	if n.InArchive() {
		res.ArchivedAt = ptr(store.FormatTime(*n.ArchivedAt))
		res.Archived = ptr(true)
	}
	if z := n.Zenn; z != nil && z.Slug != "" {
		res.Zenn = &gennotes.ZennArticle{Slug: z.Slug, Published: z.Published, Changed: n.ZennChanged(), Emoji: &z.Emoji, Type: &z.Type, Topics: tags(z.Topics)}
	}
	return res
}

// createdBy returns the created_by of the API: only the known value.
func createdBy(v string) *string {
	if v != store.CreatedByAI {
		return nil
	}
	return &v
}

func summaries(ss []*index.Summary, withSnippet bool) []*gennotes.NoteSummary {
	res := make([]*gennotes.NoteSummary, 0, len(ss))
	for _, s := range ss {
		r := &gennotes.NoteSummary{
			ID:        s.ID,
			Notebook:  s.Notebook,
			Title:     s.Title,
			Tags:      tags(s.Tags),
			CreatedAt: store.FormatTime(s.CreatedAt),
			UpdatedAt: store.FormatTime(s.UpdatedAt),
		}
		if s.TrashedNotebook != "" {
			r.TrashedNotebook = &s.TrashedNotebook
		}
		r.CreatedBy = createdBy(s.CreatedBy)
		if s.BodyFormat != "" {
			r.BodyFormat = &s.BodyFormat
		}
		r.Marks = store.CleanMarks(s.Marks)
		if s.Pinned {
			r.Pinned = ptr(true)
		}
		if s.Archived {
			r.Archived = ptr(true)
		}
		if s.ZennSlug != "" {
			r.Zenn = &gennotes.ZennArticle{Slug: s.ZennSlug, Published: s.ZennPublished, Changed: s.ZennChanged}
		}
		if withSnippet {
			r.Snippet = &s.Snippet
			r.SnippetHighlights = textRanges(s.SnippetHighlights)
		}
		if withSnippet || len(s.TitleHighlights) > 0 { // a filtered list has them
			r.TitleHighlights = textRanges(s.TitleHighlights)
		}
		res = append(res, r)
	}
	return res
}

func textRanges(spans []index.Span) []*gennotes.TextRange {
	res := make([]*gennotes.TextRange, len(spans))
	for i, sp := range spans {
		res[i] = &gennotes.TextRange{Start: sp.Start, End: sp.End}
	}
	return res
}

func tags(t []string) []string {
	if t == nil {
		return []string{}
	}
	return t
}

func ptr[T any](v T) *T { return &v }

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
