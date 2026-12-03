package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"time"

	mcpnotescli "github.com/ikawaha/ebira/gen/jsonrpc/mcp_notes/client"
	"github.com/ikawaha/ebira/internal/daemon"
	toolcontent "goa.design/goa-ai/runtime/content"
	mcpruntime "goa.design/goa-ai/runtime/mcp"
	goahttp "goa.design/goa/v3/http"
)

// The read commands (ebira search and ebira list) read notes for people at a
// terminal and for scripts. They see the notes as AI clients do, through MCP,
// so that an AI agent with a shell sees no more than through MCP: private
// notebooks and the notes of drop notebooks stay hidden. -private reads them
// as a person through the REST API, only from a terminal; this keeps an agent
// from reading them by accident, though it is no boundary against one that
// fakes a terminal (as files under the notes directory are none either).
// They never start the server, so that a script finds out it is not running.

// cliNote is a note as the read commands print it. Its JSON names are those
// of the API, which both MCP and REST use.
type cliNote struct {
	ID        string   `json:"id"`
	Notebook  string   `json:"notebook"`
	Title     string   `json:"title"`
	Tags      []string `json:"tags"`
	Marks     []string `json:"marks,omitempty"`
	Pinned    bool     `json:"pinned,omitempty"`
	Archived  bool     `json:"archived,omitempty"`
	CreatedBy string   `json:"created_by,omitempty"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
	Snippet   string   `json:"snippet,omitempty"`
	Body      *string  `json:"body,omitempty"`
}

// noteList is a page of notes, as search and list answer.
type noteList struct {
	Total         int       `json:"total"`
	ArchivedTotal int       `json:"archived_total"`
	Notes         []cliNote `json:"notes"`
}

// reader reads notes from a server, through MCP or, for -private, REST.
type reader struct {
	mcp  *mcpnotescli.Caller // nil for REST
	base *url.URL
	hc   *http.Client
}

// readFlags are the flags both read commands take.
type readFlags struct {
	notebook, tag, archived string
	limit                   int
	asJSON, body, private   bool
	notesDir, server        string
}

func (f *readFlags) add(fs *flag.FlagSet, limitUsage string, limit int) {
	fs.StringVar(&f.notebook, "notebook", "", "notebook ID to read in; search takes its sub notebooks too")
	fs.StringVar(&f.tag, "tag", "", "tag the notes have")
	fs.StringVar(&f.archived, "archived", "", "notes in the archive: exclude (the default), include or only")
	fs.IntVar(&f.limit, "limit", limit, limitUsage)
	fs.BoolVar(&f.asJSON, "json", false, "print a JSON array of the notes")
	fs.BoolVar(&f.body, "body", false, "print the body of each note too")
	fs.BoolVar(&f.private, "private", false, "read as a person, the private notebooks and drop notebooks too, from a terminal only (the default reads as AI clients do through MCP)")
	fs.StringVar(&f.notesDir, "notes", defaultNotesDir(), "notes directory whose running server is used; the server is never started")
	fs.StringVar(&f.server, "server", "", "URL of the server to use, such as http://localhost:13579")
}

// open finds the running server and makes the reader.
func (f *readFlags) open(ctx context.Context) (*reader, error) {
	if f.private && !interactive() {
		return nil, errors.New("-private reads private notebooks and works only from a terminal; without it, notes are read as AI clients see them")
	}
	base := f.server
	if base == "" {
		addr, err := runningAddr(f.notesDir)
		if err != nil {
			return nil, err
		}
		base = "http://" + addr
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("invalid server URL %q", base)
	}
	if f.private {
		hc, err := signedInClient(ctx, u)
		if err != nil {
			return nil, err
		}
		return &reader{base: u, hc: hc}, nil
	}
	bi, _ := debug.ReadBuildInfo()
	c := mcpnotescli.NewClient(u.Scheme, u.Host, http.DefaultClient, goahttp.RequestEncoder, goahttp.ResponseDecoder, false)
	caller, err := mcpnotescli.NewCaller(c, mcpruntime.ClientInfo{Name: "ebira-cli", Version: versionLabel(bi)}, mcpruntime.InputSupport{}, mcpruntime.HTTPRetryPolicy{})
	if err != nil {
		return nil, err
	}
	return &reader{mcp: caller, base: u}, nil
}

// runningAddr returns the address of the running server of notesDir, or an
// error telling how to start it.
func runningAddr(notesDir string) (string, error) {
	dir, err := absDir(notesDir)
	if err != nil {
		return "", err
	}
	sd, running, err := serverDir(dir)
	if err != nil {
		return "", err
	}
	if running {
		if st, err := daemon.ReadState(sd); err == nil {
			return st.Addr, nil
		}
	}
	return "", fmt.Errorf("the server of %s is not running; start it with ebira server start, or pass -server", dir)
}

// call runs an MCP tool, or the REST endpoint at path for -private, with the
// arguments args (query parameters for REST) and decodes the result into out.
func (r *reader) call(ctx context.Context, tool, path string, args map[string]any, out any) error {
	if r.mcp != nil {
		payload, err := json.Marshal(args)
		if err != nil {
			return err
		}
		res, err := r.mcp.CallTool(ctx, mcpruntime.CallRequest{Tool: tool, Payload: payload})
		if err != nil {
			return err
		}
		if res.IsError {
			return errors.New(toolText(res.Content))
		}
		if len(res.StructuredContent) == 0 {
			return fmt.Errorf("%s returned no structured result", tool)
		}
		return json.Unmarshal(res.StructuredContent, out)
	}
	u := r.base.JoinPath(path)
	q := url.Values{}
	for k, v := range args {
		q.Set(k, fmt.Sprint(v))
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	res, err := r.hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			return errors.New(e.Message)
		}
		return fmt.Errorf("%s: %s", path, res.Status)
	}
	return json.Unmarshal(data, out)
}

// toolText returns the text of a tool's error result.
func toolText(blocks toolcontent.Blocks) string {
	var b strings.Builder
	for _, block := range blocks {
		if t, ok := block.(*toolcontent.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	if b.Len() == 0 {
		return "the tool failed"
	}
	return b.String()
}

// note reads a note with its body.
func (r *reader) note(ctx context.Context, id string) (cliNote, error) {
	var n cliNote
	err := r.call(ctx, "get_note", "notes/"+url.PathEscape(id), map[string]any{"id": id}, &n)
	return n, err
}

// notebookNames returns the display names of the notebooks by ID, for people;
// the names of sub notebooks are "<parent> / <sub>".
func (r *reader) notebookNames(ctx context.Context) map[string]string {
	type notebook struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Parent string `json:"parent"`
	}
	var raw json.RawMessage
	if r.call(ctx, "list_notebooks", "notebooks", map[string]any{}, &raw) != nil {
		return nil
	}
	// The tool answers the list as REST does; take it under result too, as
	// MCP asks a structured result to be an object.
	var nbs []notebook
	if json.Unmarshal(raw, &nbs) != nil {
		var res struct {
			Result []notebook `json:"result"`
		}
		if json.Unmarshal(raw, &res) != nil {
			return nil
		}
		nbs = res.Result
	}
	names := make(map[string]string, len(nbs))
	for _, nb := range nbs {
		names[nb.ID] = nb.Name
	}
	for _, nb := range nbs {
		if nb.Parent != "" {
			names[nb.ID] = names[nb.Parent] + " / " + nb.Name
		}
	}
	return names
}

// withBodies reads the body of each note.
func (r *reader) withBodies(ctx context.Context, notes []cliNote) error {
	for i := range notes {
		n, err := r.note(ctx, notes[i].ID)
		if err != nil {
			return fmt.Errorf("read %s: %w", notes[i].ID, err)
		}
		notes[i].Body = n.Body
	}
	return nil
}

// runSearch runs ebira search.
func runSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	var f readFlags
	f.add(fs, "maximum number of notes, up to 200", 20)
	if err := fs.Parse(args); err != nil {
		return err
	}
	q := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(q) == "" {
		if f.tag == "" {
			return errors.New("ebira search needs a query, such as ebira search 'tag:name word'")
		}
		// Search takes no tag alone; ask for it in the query.
		q, f.tag = tagTerm(f.tag), ""
	}
	if f.limit < 1 || f.limit > 200 {
		return errors.New("-limit must be from 1 to 200")
	}
	ctx := context.Background()
	r, err := f.open(ctx)
	if err != nil {
		return err
	}
	a := map[string]any{"q": q, "limit": f.limit}
	setArgs(a, &f)
	var res noteList
	if err := r.call(ctx, "search_notes", "search", a, &res); err != nil {
		return err
	}
	return printNotes(ctx, r, &f, res, true, os.Stdout, os.Stderr)
}

// tagTerm returns the query term that asks for the tag name.
func tagTerm(name string) string {
	if strings.ContainsAny(name, " \t\"") {
		return `tag:"` + strings.ReplaceAll(name, `"`, "") + `"`
	}
	return "tag:" + name
}

// runList runs ebira list.
func runList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	var f readFlags
	f.add(fs, "maximum number of notes; 0 for all", 0)
	q := fs.String("q", "", "query to narrow the list by, as ebira search takes it, keeping its order")
	sort := fs.String("sort", "", "order: order (by hand, the default in a notebook), created, updated or title; the default is the notebook's")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v (pass a query with -q)", fs.Args())
	}
	if f.limit < 0 {
		return errors.New("-limit must not be negative")
	}
	ctx := context.Background()
	r, err := f.open(ctx)
	if err != nil {
		return err
	}
	const page = 500 // the most a list answers at once
	var all noteList
	for {
		n := page
		if f.limit > 0 {
			n = min(page, f.limit-len(all.Notes))
		}
		a := map[string]any{"limit": n, "offset": len(all.Notes)}
		setArgs(a, &f)
		if *q != "" {
			a["q"] = *q
		}
		if *sort != "" {
			a["sort"] = *sort
		}
		var res noteList
		if err := r.call(ctx, "list_notes", "notes", a, &res); err != nil {
			return err
		}
		all.Total = res.Total
		all.Notes = append(all.Notes, res.Notes...)
		if len(res.Notes) == 0 || len(all.Notes) >= res.Total || (f.limit > 0 && len(all.Notes) >= f.limit) {
			break
		}
	}
	return printNotes(ctx, r, &f, all, false, os.Stdout, os.Stderr)
}

// setArgs puts the flags both commands take into the arguments.
func setArgs(a map[string]any, f *readFlags) {
	if f.notebook != "" {
		a["notebook"] = f.notebook
	}
	if f.tag != "" {
		a["tag"] = f.tag
	}
	if f.archived != "" {
		a["archived"] = f.archived
	}
}

// printNotes prints the notes, as JSON or for people, with their bodies for
// -body; a note on stderr tells what was left out.
func printNotes(ctx context.Context, r *reader, f *readFlags, res noteList, search bool, out, errOut io.Writer) error {
	notes := res.Notes
	if notes == nil {
		notes = []cliNote{}
	}
	if f.body {
		if err := r.withBodies(ctx, notes); err != nil {
			return err
		}
	}
	if !search {
		for i := range notes {
			notes[i].Snippet = "" // list answers the start of the body, which -body gives whole
		}
	}
	if res.Total > len(notes) {
		fmt.Fprintf(errOut, "%d of %d notes; raise -limit for more\n", len(notes), res.Total)
	}
	if res.ArchivedTotal > 0 {
		fmt.Fprintf(errOut, "%d more in the archive; pass -archived include to read them\n", res.ArchivedTotal)
	}
	if f.asJSON {
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(notes)
	}
	if len(notes) == 0 {
		fmt.Fprintln(errOut, "No notes found.")
		return nil
	}
	writeNotes(out, notes, r.notebookNames(ctx), f.notebook == "" || search)
	return nil
}

// writeNotes prints notes for people: a line of the ID, the update time, the
// notebook (with where), the title, the marks and the tags, then the snippet
// or the body, if any, indented.
func writeNotes(out io.Writer, notes []cliNote, names map[string]string, where bool) {
	for i, n := range notes {
		if i > 0 && n.Body != nil {
			fmt.Fprintln(out)
		}
		var b strings.Builder
		b.WriteString(n.ID)
		b.WriteString("  ")
		b.WriteString(localTime(n.UpdatedAt))
		if where {
			b.WriteString("  ")
			b.WriteString(cmp.Or(names[n.Notebook], n.Notebook))
		}
		b.WriteString("  ")
		b.WriteString(cmp.Or(n.Title, "(untitled)"))
		for _, m := range n.Marks {
			b.WriteString(" [" + m + "]")
		}
		if n.Pinned {
			b.WriteString(" [pinned]")
		}
		if n.Archived {
			b.WriteString(" [archived]")
		}
		for _, t := range n.Tags {
			b.WriteString(" #" + strings.ReplaceAll(t, " ", "\\ "))
		}
		fmt.Fprintln(out, b.String())
		switch {
		case n.Body != nil:
			fmt.Fprintln(out)
			for line := range strings.SplitSeq(strings.TrimRight(*n.Body, "\n"), "\n") {
				fmt.Fprintln(out, strings.TrimRight("    "+line, " "))
			}
		case n.Snippet != "":
			fmt.Fprintln(out, "    "+strings.Join(strings.Fields(n.Snippet), " "))
		}
	}
}

// localTime formats an API time in the local zone, to the minute.
func localTime(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.Local().Format("2006-01-02 15:04")
}
