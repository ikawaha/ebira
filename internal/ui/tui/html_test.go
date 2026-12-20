package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	gennotes "github.com/ikawaha/ebira/gen/notes"
)

func htmlNote() *gennotes.Note {
	return &gennotes.Note{ID: "fig", Title: "図", Notebook: "inbox", BodyFormat: ptr("html"),
		Body: `<style>.secret{}</style><p>authentication flow</p>`, Version: `"v"`, UpdatedAt: "2026-12-18T10:00:00Z"}
}

func TestHTMLPreview(t *testing.T) {
	m := zoomModel(t, 100)
	m.note = htmlNote()
	m.rendered = ""
	m.renderPreview(false)
	out := ansi.Strip(m.render())
	if !strings.Contains(out, "authentication flow") || !strings.Contains(out, "HTML note") || !strings.Contains(out, "HTML") {
		t.Errorf("preview:\n%s", out)
	}
	if strings.Contains(out, "<p>") || strings.Contains(out, ".secret") {
		t.Errorf("preview shows the HTML:\n%s", out)
	}

	m.note = &gennotes.Note{ID: "pdf", Title: "p", Notebook: "inbox", BodyFormat: ptr("pdf"), Body: "<b>x</b>", Version: `"v"`, UpdatedAt: "2026-12-18T10:00:00Z"}
	m.rendered = ""
	m.renderPreview(false)
	if out := ansi.Strip(m.render()); !strings.Contains(out, "<b>x</b>") {
		t.Errorf("unknown format is not shown as it is:\n%s", out)
	}
}

func TestHTMLSourceReadOnly(t *testing.T) {
	var kept []bool
	m := sourceModel(t, htmlNote(), &kept)
	if m.src != nil {
		t.Error("the source editor edits an HTML note")
	}
}

func TestHTMLEditorKeepsBody(t *testing.T) {
	e := newEditor(darkTheme, newCatalog("en"), htmlNote(), "inbox")
	if e.field == fieldBody {
		t.Error("the editor starts in the body")
	}
	e.focus(fieldBody)
	if e.field == fieldBody {
		t.Error("the body takes the focus")
	}
	d, err := e.draft()
	if err != nil {
		t.Fatal(err)
	}
	if !d.keepBody {
		t.Error("the draft sends the body")
	}
	md := newEditor(darkTheme, newCatalog("en"), &gennotes.Note{ID: "a", Notebook: "inbox", Title: "A", Body: "x", Version: `"v"`}, "inbox")
	if d, _ := md.draft(); d.keepBody || md.field != fieldBody {
		t.Error("a Markdown note keeps its body")
	}
}

func TestCopyHTMLNote(t *testing.T) {
	n := htmlNote()
	if got := noteMarkdown(n); got != n.Body {
		t.Errorf("noteMarkdown = %q", got)
	}
}
