package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	notessvr "github.com/ikawaha/ebira/gen/http/notes/server"
	mcpnotessvr "github.com/ikawaha/ebira/gen/jsonrpc/mcp_notes/server"
	mcpnotes "github.com/ikawaha/ebira/gen/mcp_notes"
	gennotes "github.com/ikawaha/ebira/gen/notes"
	"github.com/ikawaha/ebira/internal/index"
	"github.com/ikawaha/ebira/internal/service"
	"github.com/ikawaha/ebira/internal/store"
	goahttp "goa.design/goa/v3/http"
)

// readServer serves REST and MCP as ebira serve does, with notes in a
// default notebook, a private one and the inbox (a drop notebook).
func readServer(t *testing.T) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	st, err := store.New(filepath.Join(dir, "notes"))
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Open(context.Background(), filepath.Join(dir, "index.sqlite"), index.Config{Mode: index.ModeBigram})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	svc := service.New(st, ix)
	t.Cleanup(svc.Close)

	ctx := service.AsPerson(context.Background())
	for _, nb := range []struct{ name, kind string }{{"review", "default"}, {"secret", "private"}} {
		if _, err := svc.CreateNotebook(ctx, &gennotes.CreateNotebookPayload{Name: nb.name, Kind: nb.kind}); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []struct{ nb, title, body string }{
		{"review", "PR 14381", "head 69ab3072b"},
		{"review", "PR 14390", "head 1234567"},
		{"secret", "PR 14381 notes", "private"},
		{"inbox", "PR 14381 memo", "dropped"},
	} {
		body := n.body
		if _, err := svc.Create(ctx, &gennotes.CreatePayload{Notebook: &n.nb, Title: n.title, Tags: []string{"pr", "pr-" + strings.Fields(n.title)[1]}, Body: &body}); err != nil {
			t.Fatal(err)
		}
	}

	mux := goahttp.NewMuxer()
	notessvr.Mount(mux, notessvr.New(gennotes.NewEndpoints(service.REST{Notes: svc}), mux, goahttp.RequestDecoder, goahttp.ResponseEncoder, nil, nil))
	mcpnotessvr.Mount(mux, mcpnotessvr.New(mcpnotes.NewEndpoints(mcpnotes.NewMCPAdapter(gennotes.NewEndpoints(svc), &mcpnotes.MCPAdapterOptions{ErrorMapper: mcpError})), mux, goahttp.RequestDecoder, goahttp.ResponseEncoder, nil))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestReadCommands(t *testing.T) {
	srv := readServer(t)
	ctx := context.Background()
	f := readFlags{server: srv.URL}
	ai, err := f.open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ai.mcp == nil {
		t.Fatal("the reader without -private does not use MCP")
	}
	u, _ := url.Parse(srv.URL)
	person := &reader{base: u, hc: http.DefaultClient} // as -private opens it from a terminal

	ids := func(r *reader, tool, path string, args map[string]any) []string {
		t.Helper()
		var res noteList
		if err := r.call(ctx, tool, path, args, &res); err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		var titles []string
		for _, n := range res.Notes {
			titles = append(titles, n.Title)
		}
		return titles
	}
	search := map[string]any{"q": "tag:pr-14381", "limit": 20}
	if got := ids(ai, "search_notes", "search", search); len(got) != 1 || got[0] != "PR 14381" {
		t.Errorf("search as AI = %q, want only the note of the default notebook", got)
	}
	if got := ids(person, "search_notes", "search", search); len(got) != 3 {
		t.Errorf("search as a person = %q, want the private and inbox notes too", got)
	}
	list := map[string]any{"tag": "pr", "limit": 500, "offset": 0}
	if got := ids(ai, "list_notes", "notes", list); len(got) != 2 {
		t.Errorf("list as AI = %q, want the two notes of the default notebook", got)
	}

	// -json -body: the body of each note, and an empty array for none.
	var out, errOut bytes.Buffer
	var res noteList
	if err := ai.call(ctx, "search_notes", "search", search, &res); err != nil {
		t.Fatal(err)
	}
	if err := printNotes(ctx, ai, &readFlags{asJSON: true, body: true}, res, true, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	var notes []cliNote
	if err := json.Unmarshal(out.Bytes(), &notes); err != nil {
		t.Fatalf("output %q: %v", out.String(), err)
	}
	if len(notes) != 1 || notes[0].Body == nil || *notes[0].Body != "head 69ab3072b" || notes[0].Notebook != "review" {
		t.Errorf("JSON = %s, want the note with its body", out.String())
	}
	out.Reset()
	if err := printNotes(ctx, ai, &readFlags{asJSON: true}, noteList{}, true, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Errorf("JSON of no notes = %q, want []", out.String())
	}

	// For people: a line per note, with the notebook's name.
	out.Reset()
	if err := printNotes(ctx, ai, &readFlags{}, res, true, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if line := out.String(); !strings.Contains(line, "  review  PR 14381 #pr #pr-14381\n") || !strings.Contains(line, "    head 69ab3072b\n") {
		t.Errorf("output for people = %q", line)
	}
}

func TestPrivateNeedsTerminal(t *testing.T) {
	if interactive() {
		t.Skip("the standard input is a terminal")
	}
	f := readFlags{private: true, server: "http://localhost:1"}
	if _, err := f.open(context.Background()); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Errorf("-private without a terminal: %v, want an error", err)
	}
}

func TestTagTerm(t *testing.T) {
	for name, want := range map[string]string{"pr-1": "tag:pr-1", "two words": `tag:"two words"`} {
		if got := tagTerm(name); got != want {
			t.Errorf("tagTerm(%q) = %q, want %q", name, got, want)
		}
	}
}
