package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gennotes "github.com/ikawaha/ebira/gen/notes"
	"github.com/ikawaha/ebira/internal/history"
)

const htmlDoc = `<!DOCTYPE html><html><body><p>authentication flow</p></body></html>`

func TestAIHTMLNote(t *testing.T) {
	ai := context.Background()
	person := AsPerson(ai)
	svc, dir := newTestService(t)
	nb, err := svc.CreateAiNotebook(ai, &gennotes.CreateAiNotebookPayload{Name: "shared"})
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateAiNote(ai, &gennotes.CreateAiNotePayload{Notebook: nb.ID, Title: "図", BodyFormat: ptr("html"), Body: ptr(htmlDoc)})
	if err != nil {
		t.Fatal(err)
	}
	n, err := svc.Get(ai, &gennotes.GetPayload{ID: created.ID, Q: ptr("authentication")})
	if err != nil {
		t.Fatal(err)
	}
	if n.BodyFormat == nil || *n.BodyFormat != "html" || n.Body != htmlDoc || len(n.BodyHighlights) != 0 {
		t.Errorf("get: format %v, body %q, highlights %v", n.BodyFormat, n.Body, n.BodyHighlights)
	}
	res, err := svc.Search(ai, &gennotes.SearchPayload{Q: "authentication", Archived: "exclude", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 1 || res.Notes[0].Snippet == nil || strings.Contains(*res.Notes[0].Snippet, "<") ||
		res.Notes[0].BodyFormat == nil || *res.Notes[0].BodyFormat != "html" {
		t.Errorf("search: %+v", res.Notes)
	}
	u, err := svc.UpdateAiNote(ai, &gennotes.UpdateAiNotePayload{ID: n.ID, Version: n.Version,
		Edits: []*gennotes.NoteEdit{{Old: "authentication", New: "authorization"}}})
	if err != nil {
		t.Fatal(err)
	}
	if u.BodyFormat == nil || *u.BodyFormat != "html" || !strings.Contains(u.Body, "authorization flow") {
		t.Errorf("update: format %v, body %q", u.BodyFormat, u.Body)
	}
	p, err := svc.Update(person, &gennotes.UpdatePayload{ID: n.ID, Title: ptr("図2"), IfMatch: &u.Version})
	if err != nil {
		t.Fatal(err)
	}
	if p.BodyFormat == nil || *p.BodyFormat != "html" || p.Body != u.Body {
		t.Errorf("people's update: format %v, body %q", p.BodyFormat, p.Body)
	}

	md, err := svc.CreateAiNote(ai, &gennotes.CreateAiNotePayload{Notebook: nb.ID, Title: "md", BodyFormat: ptr("markdown"), Body: ptr("x")})
	if err != nil {
		t.Fatal(err)
	}
	if g, err := svc.Get(ai, &gennotes.GetPayload{ID: md.ID}); err != nil || g.BodyFormat != nil {
		t.Errorf("Markdown note: %v, %v", g, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, nb.ID, md.ID+".yaml")); strings.Contains(string(b), "body_format") {
		t.Errorf("Markdown note file:\n%s", b)
	}
}

func TestUnknownBodyFormat(t *testing.T) {
	ai := context.Background()
	svc, dir := newTestService(t)
	nb, err := svc.CreateAiNotebook(ai, &gennotes.CreateAiNotebookPayload{Name: "shared"})
	if err != nil {
		t.Fatal(err)
	}
	raw := "title: p\ntags: []\ncreated_at: 2026-12-18T10:00:00.000Z\nupdated_at: 2026-12-18T10:00:00.000Z\nbody_format: pdf\nbody: |\n  <b>x</b>\n"
	if err := os.WriteFile(filepath.Join(dir, nb.ID, "pdfnote.yaml"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := svc.Get(ai, &gennotes.GetPayload{ID: "pdfnote"})
	if err != nil {
		t.Fatal(err)
	}
	if n.BodyFormat == nil || *n.BodyFormat != "pdf" || n.Body != "<b>x</b>\n" {
		t.Errorf("get: format %v, body %q", n.BodyFormat, n.Body)
	}
	for _, f := range []string{"pdf", "HTML"} {
		if _, err := svc.CreateAiNote(ai, &gennotes.CreateAiNotePayload{Notebook: nb.ID, Title: "x", BodyFormat: ptr(f)}); errorName(err) != "bad_request" {
			t.Errorf("create with %q: err = %v", f, err)
		}
	}
}

func TestHTMLNoteMoves(t *testing.T) {
	ai := context.Background()
	person := AsPerson(ai)
	svc, dir := newTestService(t)
	h, err := history.New(filepath.Join(filepath.Dir(dir), "history"))
	if err != nil {
		t.Fatal(err)
	}
	svc.SetHistory(h)
	a, err := svc.CreateAiNotebook(ai, &gennotes.CreateAiNotebookPayload{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.CreateAiNotebook(ai, &gennotes.CreateAiNotebookPayload{Name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateAiNote(ai, &gennotes.CreateAiNotePayload{Notebook: a.ID, Title: "図", BodyFormat: ptr("html"), Body: ptr(htmlDoc)})
	if err != nil {
		t.Fatal(err)
	}
	id := created.ID
	check := func(step string) *gennotes.Note {
		t.Helper()
		n, err := svc.Get(person, &gennotes.GetPayload{ID: id})
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if n.BodyFormat == nil || *n.BodyFormat != "html" {
			t.Errorf("%s: format %v", step, n.BodyFormat)
		}
		return n
	}
	if err := svc.Delete(person, &gennotes.DeletePayload{ID: id}); err != nil {
		t.Fatal(err)
	}
	check("trash")
	if _, err := svc.Restore(person, &gennotes.RestorePayload{ID: id}); err != nil {
		t.Fatal(err)
	}
	check("restore")
	if err := svc.ArchiveNotes(person, &gennotes.ArchiveNotesPayload{Ids: []string{id}, Archived: true}); err != nil {
		t.Fatal(err)
	}
	check("archive")
	if err := svc.ArchiveNotes(person, &gennotes.ArchiveNotesPayload{Ids: []string{id}, Archived: false}); err != nil {
		t.Fatal(err)
	}
	n := check("unarchive")
	n, err = svc.UpdateAiNote(ai, &gennotes.UpdateAiNotePayload{ID: id, Version: n.Version, Notebook: &b.ID, Body: ptr("<p>new</p>")})
	if err != nil {
		t.Fatal(err)
	}
	if n.Notebook != b.ID {
		t.Errorf("notebook = %q", n.Notebook)
	}
	check("move")
	vs, err := svc.History(person, &gennotes.HistoryPayload{ID: id})
	if err != nil || len(vs) == 0 {
		t.Fatalf("history: %v, %v", vs, err)
	}
	v, err := svc.HistoryVersion(person, &gennotes.HistoryVersionPayload{ID: id, Rev: vs[0].Rev})
	if err != nil {
		t.Fatal(err)
	}
	if v.Body != htmlDoc {
		t.Errorf("version body = %q", v.Body)
	}
}
