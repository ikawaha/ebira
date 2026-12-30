package tui

import (
	"fmt"
	"image/color"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ikawaha/ebira/internal/htmltext"

	gennotes "github.com/ikawaha/ebira/gen/notes"
)

// theme holds the colors of the UI.
type theme struct {
	dark                                                   bool
	accent, fg, dim, border, selBg, ok, warn, err, badgeFg color.Color
}

var (
	darkTheme = theme{
		dark:   true,
		accent: lipgloss.Color("#7aa2f7"), fg: lipgloss.Color("#c0caf5"), dim: lipgloss.Color("#737aa2"),
		border: lipgloss.Color("#3b4261"), selBg: lipgloss.Color("#283457"),
		ok: lipgloss.Color("#9ece6a"), warn: lipgloss.Color("#e0af68"), err: lipgloss.Color("#f7768e"),
		badgeFg: lipgloss.Color("#1a1b26"),
	}
	lightTheme = theme{
		accent: lipgloss.Color("#2e7de9"), fg: lipgloss.Color("#3760bf"), dim: lipgloss.Color("#848cb5"),
		border: lipgloss.Color("#a8aecb"), selBg: lipgloss.Color("#c4c8da"),
		ok: lipgloss.Color("#587539"), warn: lipgloss.Color("#8c6c3e"), err: lipgloss.Color("#f52a65"),
		badgeFg: lipgloss.Color("#e1e2e7"),
	}
)

func (t theme) style(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

// markdown renders note bodies, caching a renderer per width.
type markdown struct {
	style string
	width int
	r     *glamour.TermRenderer
}

func newMarkdown(style string) *markdown { return &markdown{style: style} }

func (md *markdown) render(s string, width int) string {
	if md.r == nil || md.width != width {
		r, err := glamour.NewTermRenderer(glamour.WithStandardStyle(md.style), glamour.WithWordWrap(width))
		if err != nil {
			return s
		}
		md.r, md.width = r, width
	}
	out, err := md.r.Render(s)
	if err != nil {
		return s
	}
	return strings.Trim(out, "\n")
}

// localImage matches a reference to an image of a note in a body: a path
// relative to the note file, <id>.assets/<name>.
// A size after the path, as =300x, is dropped with it.
var localImage = regexp.MustCompile(`!\[[^\]]*\]\(<?([a-z0-9][a-z0-9_-]{0,63})\.assets/([^)\s>]+)>?(?:\s+=\d*x\d*)?\)`)

// showImages replaces the images of notes in a body, which a terminal cannot
// show, with their names. Glamour would print the relative path as a link.
func showImages(body string) string {
	return localImage.ReplaceAllStringFunc(body, func(ref string) string {
		name := localImage.FindStringSubmatch(ref)[2]
		if u, err := url.PathUnescape(name); err == nil {
			name = u
		}
		return "[image: " + name + "]"
	})
}

const (
	itemHeight    = 2   // lines per note in the list
	narrowWidth   = 70  // below this width only one pane is shown
	wideWidth     = 110 // from this width the notebook pane is shown
	notebookWidth = 22
)

type layout struct {
	paneTop, paneH                       int
	showNotebooks, showList, showPreview bool
	notebookW                            int
	listX, listW                         int
	previewX, previewW                   int
}

func (m *Model) computeLayout() layout {
	l := layout{paneTop: 1, paneH: max(3, m.height-2)}
	if m.width < narrowWidth || m.zoom && (m.focus == focusPreview || m.focus == focusEdit) {
		switch m.focus {
		case focusPreview, focusEdit:
			l.showPreview, l.previewW = true, m.width
		case focusNotebooks:
			l.showNotebooks, l.notebookW = true, m.width
		default:
			l.showList, l.listW = true, m.width
		}
		return l
	}
	l.showList, l.showPreview = true, true
	if m.width >= wideWidth {
		l.showNotebooks, l.notebookW, l.listX = true, notebookWidth, notebookWidth
	}
	l.listW = max(28, min(48, m.width/3))
	l.previewX = l.listX + l.listW
	l.previewW = m.width - l.previewX
	return l
}

// layout resizes the preview after a size or focus change.
func (m *Model) layout() {
	l := m.computeLayout()
	m.vp.SetWidth(max(1, l.previewW-2))
	m.vp.SetHeight(max(1, l.paneH-2))
	m.input.SetWidth(max(10, m.width/3))
	if m.edit != nil {
		m.edit.resize(max(1, l.previewW-2), max(1, l.paneH-2))
	}
	if m.src != nil {
		m.src.resize(max(1, l.previewW-2), max(1, l.paneH-2))
	}
	m.scrollList()
	m.renderPreview(true)
}

func (m *Model) visibleItems() int {
	return max(1, (m.computeLayout().paneH-2)/itemHeight)
}

// listLine is a line of the note list: a line of the item at index note, or
// of separator sep (note -1).
type listLine struct {
	note int
	sep  *gennotes.Separator
}

// listLines lays out the note list from the item at index top in h lines:
// each item in itemHeight lines, after the separators that come before it in
// one line each, and the separators after the last item at the end. An item
// that does not fit whole is left out.
func (m *Model) listLines(top, h int) []listLine {
	before := map[string][]*gennotes.Separator{}
	for _, sep := range m.seps {
		k := ""
		if sep.Before != nil {
			k = *sep.Before
		}
		before[k] = append(before[k], sep)
	}
	var lines []listLine
	for i := top; i < len(m.items); i++ {
		seps := before[m.items[i].ID]
		if len(lines)+len(seps)+itemHeight > h {
			return lines
		}
		for _, sep := range seps {
			lines = append(lines, listLine{note: -1, sep: sep})
		}
		for range itemHeight {
			lines = append(lines, listLine{note: i})
		}
	}
	for _, sep := range before[""] {
		if len(lines) < h {
			lines = append(lines, listLine{note: -1, sep: sep})
		}
	}
	return lines
}

// shownItems returns the number of items shown from the item at index top.
func (m *Model) shownItems(top int) int {
	n := 0
	for _, l := range m.listLines(top, m.computeLayout().paneH-2) {
		if l.note >= 0 {
			n++
		}
	}
	return max(1, n/itemHeight)
}

// scrollList keeps the selected item visible.
func (m *Model) scrollList() {
	if m.sel < m.top {
		m.top = m.sel
	}
	for m.top < m.sel && m.sel >= m.top+m.shownItems(m.top) {
		m.top++
	}
	// No room left below the last item.
	for m.top > 0 && m.shownItems(m.top-1) > len(m.items)-m.top {
		m.top--
	}
	m.top = max(0, min(m.top, max(0, len(m.items)-1)))
}

// renderPreview renders the current note into the viewport. keepOffset keeps
// the scroll position, for re-renders of the same note.
func (m *Model) renderPreview(keepOffset bool) {
	width := m.vp.Width()
	if m.answerOn && m.answer != nil {
		m.renderAnswer(width, keepOffset)
		return
	}
	if m.note == nil {
		m.rendered, m.matches, m.matchIdx = "", nil, -1
		m.vp.SetContent(m.th.style(m.th.dim).Render("\n  " + m.tr.t("preview.none")))
		return
	}
	raw, bodyText, bodyHL := m.source, m.note.Body, m.note.BodyHighlights
	if m.peeking() {
		// The body being edited, unsaved changes included; the matches of
		// the search are those of the saved one.
		raw, bodyText = false, m.src.body.Value()
		if bodyText != m.note.Body {
			bodyHL = nil
		}
	}
	key := fmt.Sprintf("%s/%d/%s/%t/%t", m.note.Version, width, m.noteQ, m.source, m.peek)
	if key == m.rendered {
		return
	}
	m.rendered = key
	var b strings.Builder
	on := m.highlightOn()
	title, _ := highlightANSI(lipgloss.NewStyle().Bold(true).Foreground(m.th.fg).Render(m.note.Title), highlightWords(m.note.Title, m.note.TitleHighlights), on)
	lead := "\n  "
	if badge, _ := noteMarkBadge(m.note.Marks); badge != "" {
		lead = "\n " + badge + " "
	}
	b.WriteString(lead + title + "\n")
	nb := m.notebookLabel(m.note.Notebook)
	if m.note.TrashedNotebook != nil {
		nb += " / " + strings.TrimPrefix(m.notebookName(trashedPrefix+*m.note.TrashedNotebook), "↳ ")
	}
	if m.note.TrashedFrom != nil {
		nb += " " + m.tr.t("preview.from", "notebook", m.notebookLabel(*m.note.TrashedFrom))
	}
	meta := []string{nb, formatTime(m.note.UpdatedAt), m.note.ID}
	switch {
	case m.note.ArchivedAt != nil:
		meta = append(meta, archiveIcon+" "+m.tr.t("preview.archived", "time", formatTime(*m.note.ArchivedAt)))
	case m.archivedNotebook(m.note.Notebook) != nil:
		meta = append(meta, archiveIcon+" "+m.tr.t("preview.archivedWithNotebook"))
	}
	if len(m.note.Tags) > 0 {
		meta = append([]string{tagList(m.note.Tags)}, meta...)
	}
	if notePinned(m.note) {
		meta = append(meta, pinMark+" "+m.tr.t("preview.pinned"))
	}
	if createdByAI(m.note.CreatedBy) {
		meta = append(meta, aiMark+" AI")
	}
	if isHTMLNote(m.note) {
		meta = append(meta, "HTML")
	}
	if z := m.note.Zenn; z != nil && m.zenn {
		key := "preview.zennDraft"
		if z.Published {
			key = "preview.zennPublished"
		}
		mark := zennMark
		if z.Changed {
			mark += zennChangedMark
		}
		meta = append(meta, mark+" "+m.tr.t(key))
	}
	b.WriteString("  " + m.th.style(m.th.dim).Render(strings.Join(meta, " · ")) + "\n")
	b.WriteString("  " + m.th.style(m.th.border).Render(strings.Repeat("─", max(0, width-4))) + "\n")
	header := strings.Count(b.String(), "\n")
	m.pvHead, m.pvHeadLines = b.String(), header
	var text string
	switch {
	case raw:
	case isHTMLNote(m.note):
		// The text of the page: the TUI cannot show it as a page, and the
		// matches of the search fall on the HTML, not on this text.
		bodyText, bodyHL = htmltext.Extract(m.note.Body), nil
		text = "  " + m.th.style(m.th.dim).Render(m.tr.t("preview.html")) + "\n\n" +
			lipgloss.NewStyle().PaddingLeft(2).Width(max(20, width-1)).Render(bodyText)
	case bodyLocked(m.note):
		// A format the TUI does not know: the body as it is.
		bodyHL = nil
		raw = true
	default:
		text = m.md.render(showImages(bodyText), max(20, width-2))
	}
	if raw {
		// The Markdown itself, as the source editor shows it, of a note
		// that cannot be edited there, such as one in the trash.
		text = lipgloss.NewStyle().PaddingLeft(2).Width(max(20, width-1)).Render(m.note.Body)
	}
	body, lines := highlightANSI(text, highlightWords(bodyText, bodyHL), on)
	m.pvBody = body
	m.matches = m.matches[:0]
	for _, l := range lines {
		m.matches = append(m.matches, header+l)
	}
	offset := m.vp.YOffset()
	m.paintFind()
	switch {
	case keepOffset:
		m.vp.SetYOffset(offset)
	case len(m.matches) > 0:
		// Show the first match of a new note or query.
		m.matchIdx = 0
		m.showMatch()
		return
	default:
		m.vp.GotoTop()
	}
	m.matchIdx = -1
}

// renderAnswer renders the last question and its answer into the viewport.
func (m *Model) renderAnswer(width int, keepOffset bool) {
	a := m.answer
	m.rendered, m.matches, m.matchIdx = "", nil, -1 // render the note again when the answer is closed
	// block indents and wraps text by the width of the preview.
	block := lipgloss.NewStyle().PaddingLeft(2).Width(max(10, width-2))
	var b strings.Builder
	q := lipgloss.NewStyle().Bold(true).Foreground(m.th.fg).Width(max(10, width-7)).Render(a.question)
	b.WriteString("\n" + lipgloss.JoinHorizontal(lipgloss.Top, "  "+m.th.style(m.th.accent).Bold(true).Render("Q. "), q) + "\n")
	b.WriteString("  " + m.th.style(m.th.border).Render(strings.Repeat("─", max(0, width-4))) + "\n")
	switch {
	case a.pending:
		b.WriteString("\n  " + m.th.style(m.th.dim).Render(m.tr.t("answer.thinking")))
	case a.err != nil:
		b.WriteString("\n" + block.Foreground(m.th.err).Render(errorMessage(a.err)))
	default:
		b.WriteString(m.md.render(a.text, max(20, width-2)))
	}
	offset := m.vp.YOffset()
	m.vp.SetContent(b.String())
	if keepOffset {
		m.vp.SetYOffset(offset)
	} else {
		m.vp.GotoTop()
	}
}

// showMatch scrolls the preview to the current match, unless it is visible.
func (m *Model) showMatch() {
	line := m.matches[m.matchIdx]
	if top := m.vp.YOffset(); line < top || line >= top+m.vp.Height() {
		m.vp.SetYOffset(max(0, line-2))
	}
}

// highlightOn returns the escape sequence that starts a highlighted match.
func (m Model) highlightOn() string {
	s := lipgloss.NewStyle().Foreground(m.th.badgeFg).Background(m.th.warn).Render("x")
	return s[:strings.Index(s, "x")]
}

func (m Model) View() tea.View {
	v := tea.NewView(stripStrings(m.render()))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "ebira"
	return v
}

// stripStrings drops the control strings from s: DCS, SOS, PM and APC, with
// ESC or as C1 controls, up to their ST, or only the introducer of one
// without an ST, so that it starts none. The renderer passes them to the
// terminal as they are, which may act on them (answer a request, redefine
// keys, draw an image), and the text of notes may hold them. The TUI uses
// none itself; they take no width, so the layout stays as it was.
func stripStrings(s string) string {
	var b strings.Builder
	start := 0
	for i := 0; i < len(s); {
		n := 0 // the length of the introducer at i
		switch {
		case s[i] == 0x1b && i+1 < len(s) && strings.IndexByte("PX^_", s[i+1]) >= 0:
			n = 2
		case s[i] == 0xc2 && i+1 < len(s) && (s[i+1] == 0x90 || s[i+1] == 0x98 || s[i+1] == 0x9e || s[i+1] == 0x9f):
			n = 2
		}
		if n == 0 {
			i++
			continue
		}
		b.WriteString(s[start:i])
		end := -1
		for _, st := range []string{"\x1b\\", "\u009c"} {
			if j := strings.Index(s[i+n:], st); j >= 0 && (end < 0 || i+n+j+len(st) < end) {
				end = i + n + j + len(st)
			}
		}
		if end < 0 {
			end = i + n
		}
		i, start = end, end
	}
	if start == 0 {
		return s
	}
	b.WriteString(s[start:])
	return b.String()
}

func (m Model) render() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	l := m.computeLayout()
	var panes []string
	if m.passkey != nil {
		// Nothing else can be shown until the TUI signs in.
		return strings.Join([]string{m.renderHeader(), m.renderSignIn(m.width, l.paneH), m.renderFooter()}, "\n")
	}
	if l.showNotebooks {
		panes = append(panes, m.renderNotebooks(l.notebookW, l.paneH))
	}
	if l.showList {
		panes = append(panes, m.renderList(l.listW, l.paneH))
	}
	if l.showPreview && m.edit != nil {
		title := m.tr.t("pane.newNote")
		if m.edit.id != "" {
			title = m.tr.t("pane.editing", "id", m.edit.id)
		}
		if m.edit.dirty() {
			title += "  " + m.tr.t("pane.modified")
		}
		if m.edit.outside {
			title += "  " + m.tr.t("pane.changedOutside")
		}
		panes = append(panes, m.box(title, m.edit.view(m.th, l.previewW-2), l.previewW, l.paneH, true))
	} else if l.showPreview && m.showsSource() {
		title := m.tr.t("pane.editing", "id", m.src.id)
		if m.src.dirty() {
			title += "  " + m.tr.t("pane.modified")
		}
		if m.src.dirty() && m.src.saving == "" && m.src.version != m.note.Version {
			title += "  " + m.tr.t("pane.changedOutside")
		}
		lines := m.src.view(m.th, l.previewW-2)
		head := len(m.src.inputs) + 1 // the fields and the rule above the body
		lines = append(lines[:head:head], m.findLinesOf(lines[head:])...)
		panes = append(panes, m.box(title, lines, l.previewW, l.paneH, m.focus == focusPreview))
	} else if l.showPreview {
		title := m.tr.t("pane.preview")
		switch {
		case m.answerOn && m.answer != nil && m.answer.pending:
			title = m.tr.t("pane.asking")
		case m.answerOn && m.answer != nil:
			title = m.tr.t("pane.answer")
		case m.note != nil:
			title = m.note.Title
		}
		if m.peeking() {
			title += "  " + m.tr.t("pane.rendered")
			if m.src.dirty() {
				title += "  " + m.tr.t("pane.modified")
			}
		}
		lines := strings.Split(m.vp.View(), "\n")
		if pct := m.vp.ScrollPercent(); m.vp.TotalLineCount() > m.vp.Height() {
			title = fmt.Sprintf("%s  %d%%", title, int(pct*100))
		}
		panes = append(panes, m.box(title, lines, l.previewW, l.paneH, m.focus == focusPreview))
	}
	return strings.Join([]string{
		m.renderHeader(),
		lipgloss.JoinHorizontal(lipgloss.Top, panes...),
		m.renderFooter(),
	}, "\n")
}

func (m Model) renderHeader() string {
	badge := lipgloss.NewStyle().Bold(true).Foreground(m.th.badgeFg).Background(m.th.accent).Padding(0, 1).Render("ebira")
	var search string
	switch {
	case m.focus == focusSearch:
		search = m.th.style(m.th.accent).Render(" / ") + m.input.View()
	case m.query != "":
		search = m.th.style(m.th.dim).Render(" / ") + m.th.style(m.th.fg).Render(m.query) + m.th.style(m.th.dim).Render("  "+m.tr.t("header.clear"))
	case m.filter:
		search = m.th.style(m.th.dim).Render(" / " + m.tr.t("header.filter"))
	default:
		search = m.th.style(m.th.dim).Render(" / " + m.tr.t("header.search"))
	}

	var right []string
	if m.filtered() {
		right = append(right, m.th.style(m.th.dim).Render(m.tr.t("header.filtered", "n", m.total)))
	} else if m.query != "" {
		right = append(right, m.th.style(m.th.dim).Render(m.tr.t("header.hits", "n", m.total, "mode", m.mode)))
	} else {
		right = append(right, m.th.style(m.th.dim).Render(m.tr.t("header.notes", "n", m.total)))
	}
	if m.live {
		right = append(right, m.th.style(m.th.ok).Render(m.tr.t("header.live")))
	} else {
		right = append(right, m.th.style(m.th.err).Render(m.tr.t("header.offline")))
	}
	r := strings.Join(right, "  ") + " "
	left := badge + search
	gap := m.width - ansi.StringWidth(left) - ansi.StringWidth(r)
	if gap < 1 {
		return ansi.Truncate(left, m.width, "…")
	}
	return left + strings.Repeat(" ", gap) + r
}

func (m Model) renderList(w, h int) string {
	innerW := w - 2
	var lines []string
	if len(m.items) == 0 {
		msg := m.tr.t("list.empty")
		if m.query != "" {
			msg = m.tr.t("list.noMatches")
			if m.archivedHits > 0 {
				msg = m.tr.t("list.noMatchesArchive", "n", m.archivedHits)
			}
			if m.everywhereHits > 0 {
				msg = m.tr.t("list.noMatchesEverywhere", "n", m.everywhereHits)
			}
		}
		if _, ok := trashedID(m.notebook); ok {
			msg = m.tr.t("list.trashedNotebook")
		}
		if m.notebook == archivePrefix && m.query == "" {
			msg = m.tr.t("list.archive")
		}
		lines = append(lines, "", " "+m.th.style(m.th.dim).Render(msg))
	}
	layout := m.listLines(m.top, h-2)
	for li, l := range layout {
		if l.sep != nil {
			lines = append(lines, m.separatorLine(l.sep, innerW))
			continue
		}
		if li > 0 && layout[li-1].note == l.note {
			continue // the second line of the item, drawn with the first
		}
		i := l.note
		it := m.items[i]
		sub := formatTime(it.UpdatedAt)
		if len(it.Tags) > 0 {
			sub = tagList(it.Tags) + " · " + sub
		}
		var subHL []*gennotes.TextRange
		if it.Snippet != nil && *it.Snippet != "" {
			sub, subHL = *it.Snippet, it.SnippetHighlights
		}
		if m.acrossNotebooks() {
			prefix := m.notebookLabel(it.Notebook) + " · "
			sub, subHL = prefix+sub, shiftRanges(subHL, prefix)
		}
		title, titleHL := " "+it.Title, shiftRanges(it.TitleHighlights, " ")
		sub, subHL = "   "+sub, shiftRanges(subHL, "   ")
		titleSt, subSt, lead := lipgloss.NewStyle().Foreground(m.th.fg), m.th.style(m.th.dim), " "
		if i == m.sel {
			lead = m.th.style(m.th.accent).Background(m.th.selBg).Render("▌")
			titleSt, subSt = titleSt.Background(m.th.selBg).Bold(true), subSt.Background(m.th.selBg)
		}
		hl := lipgloss.NewStyle().Foreground(m.th.badgeFg).Background(m.th.warn)
		// The mark of the note goes before the title, drawn on the background
		// of the row; the pin goes at the end of the title line, apart from
		// the title, so that a long title is cut instead. Who made the note
		// is told in the preview.
		badge, badgeW := styledMarkBadge(it.Marks, titleSt)
		titleLine := badge + padHighlight(title, titleHL, titleSt, hl.Bold(true), innerW-1-badgeW)
		mark := ""
		if pinned(it) {
			mark += " " + pinMark
		}
		if it.Zenn != nil && m.zenn {
			mark += " " + zennMark
			if it.Zenn.Changed {
				mark += zennChangedMark
			}
		}
		if mark != "" {
			mark += " "
			titleLine = badge + padHighlight(title, titleHL, titleSt, hl.Bold(true), innerW-1-badgeW-ansi.StringWidth(mark)) + titleSt.Render(mark)
		}
		lines = append(lines,
			lead+titleLine,
			lead+padHighlight(sub, subHL, subSt, hl, innerW-1),
		)
	}
	title := m.tr.t("pane.notes", "sort", m.tr.t("sort."+m.currentSort()))
	if m.filtered() {
		title = m.tr.t("pane.filter", "sort", m.tr.t("sort."+m.currentSort()))
	} else if m.query != "" {
		title = m.tr.t("pane.search")
		// The search leaves the archive out; it tells how many match there,
		// which the archive row of the notebook column finds.
		if m.archivedHits > 0 && len(m.items) > 0 {
			title += " · " + m.tr.t("list.archiveHits", "n", m.archivedHits)
		}
	}
	if !m.computeLayout().showNotebooks {
		title += " · " + m.notebookLabel(m.notebook)
	}
	if len(m.items) > 0 {
		title = fmt.Sprintf("%s  %d/%d", title, m.sel+1, len(m.items))
	}
	return m.box(title, lines, w, h, m.focus == focusList || m.focus == focusSearch)
}

// separatorLine draws separator sep in a line of width w: its heading, a rule
// in its color and its date, dim, as the cursor skips it.
func (m Model) separatorLine(sep *gennotes.Separator, w int) string {
	left, right := " ", ""
	if sep.Title != nil {
		left = " " + ansi.Truncate(*sep.Title, max(1, w*2/3), "…") + " "
	}
	if sep.Date != nil {
		right = " " + *sep.Date + " "
	}
	rule := max(1, w-ansi.StringWidth(left)-ansi.StringWidth(right))
	st := m.th.style(m.th.dim)
	rs := st // the rule takes the color of the separator, as a color mark
	if sep.Color != nil {
		if c, ok := markColors[*sep.Color]; ok {
			rs = rs.Foreground(c)
		}
	}
	return st.Bold(true).Render(left) + rs.Render(strings.Repeat("─", rule)) + st.Render(right)
}

func (m Model) renderNotebooks(w, h int) string {
	innerW := w - 2
	var lines []string
	rows := m.notebookRows()
	for _, r := range rows[min(m.notebookTop(h-2), len(rows)):] {
		// The icon has a column of its own before the name, kept even without
		// an icon, so that the names line up. The arrow of a notebook in the
		// trash goes before it, one column to the right of the trash.
		icon, name := kindIcon(r.kind), m.notebookName(r.id)
		if t, ok := tagOf(r.id); ok {
			icon, name = tagPrefix, t
		}
		if r.id == trashNotebook {
			icon = trashIcon
		}
		if r.id == archivePrefix {
			icon = archiveIcon
		}
		nest := ""
		if id, ok := archivedID(r.id); ok {
			nest, name = "↳ ", strings.TrimPrefix(name, "↳ ")
			if nb := m.anyNotebook(id); nb != nil && nb.Parent != nil {
				// A sub notebook, under its parent.
				nest, name = "  ↳ ", nb.Name
			}
		} else if tid, ok := trashedID(r.id); ok {
			nest, name = "↳ ", strings.TrimPrefix(name, "↳ ")
			if nb := m.trashedNotebook(tid); nb != nil && nb.Parent != nil {
				// A sub notebook deleted with its parent, under it.
				nest, name = "  ↳ ", nb.Name
			}
		} else if nb := m.notebookOf(r.id); nb != nil && nb.Parent != nil {
			// A sub notebook, under its parent, with the icon of the kind
			// in effect.
			nest, name = "↳ ", nb.Name
		}
		label := " " + nest + pad(icon, iconWidth) + " " + name
		count := fmt.Sprintf(" %d ", r.count) // the space keeps a long name apart
		line := pad(label, innerW-1-ansi.StringWidth(count)) + count
		if r.id == m.notebook {
			mark := m.th.style(m.th.accent).Background(m.th.selBg).Render("▌")
			lines = append(lines, mark+lipgloss.NewStyle().Background(m.th.selBg).Bold(true).Foreground(m.th.fg).Render(line))
			continue
		}
		st := lipgloss.NewStyle().Foreground(m.th.fg)
		if r.id == trashNotebook || inArchive(r.id) {
			st = m.th.style(m.th.dim)
		}
		lines = append(lines, " "+st.Render(line))
	}
	title := m.tr.t("pane.notebooks")
	if m.sideTags {
		title = m.tr.t("pane.tags")
	}
	return m.box(title, lines, w, h, m.focus == focusNotebooks)
}

// kindIcon is the icon of a notebook kind: people in silhouette for the
// notebooks people share with AI (AI clients may write their notes), an inbox
// tray for the drop ones (AI clients may only add notes), a lock for the
// private ones (hidden from AI clients), and none for the default kind.
func kindIcon(kind string) string {
	switch kind {
	case "collab":
		return "👥"
	case "drop":
		return "📥"
	case "private":
		return "🔒"
	}
	return ""
}

// trashIcon is the icon of the trash, which has no kind: the litter in its
// bin, an emoji drawn as one by default and so two cells wide in every
// terminal, as the icons of the kinds. The wastebasket is drawn as text by
// default, and terminals disagree on its width even with the variation
// selector for the emoji presentation.
const trashIcon = "\U0001F6AE"

// archiveIcon is the icon of the archive: a package, an emoji drawn as one by
// default, two cells wide as the trash.
const archiveIcon = "\U0001F4E6"

// iconWidth is the width of the column of the icons in the notebook column:
// the icons of the kinds are wide characters.
const iconWidth = 2

// aiMark is the mark of a note created by an AI client, shown at the end of
// its line in the list and of the preview's meta line: a four pointed star,
// the sparkles that apps put on what AI made, as a narrow character that
// keeps the columns aligned in every terminal and takes the color of the text.
const aiMark = "\u2726"

// zennMark is the mark of a note written to Zenn as an article, at the end
// of its line in the list and of the preview's meta line: an arrow going out,
// a narrow character in every terminal, as aiMark is (the arrows that are
// ambiguous in width, such as the one up and right, are not).
const zennMark = "\u21d7"

// zennChangedMark follows zennMark when the note changed since it was
// written, so that its article lags behind.
const zennChangedMark = "*"

func createdByAI(v *string) bool { return v != nil && *v == "ai" }

// notebookName is the display name of a notebook filter.
func (m Model) notebookName(id string) string {
	if id == "" {
		return m.tr.t("notebook.all")
	}
	if t, ok := tagOf(id); ok {
		return "# " + t
	}
	if id == archivePrefix {
		return m.tr.t("notebook.archive")
	}
	if aid, ok := archivedID(id); ok {
		if nb := m.anyNotebook(aid); nb != nil {
			if nb.Parent != nil {
				return m.notebookName(archivePrefix+*nb.Parent) + " / " + nb.Name
			}
			return "↳ " + strings.TrimPrefix(m.notebookName(aid), "↳ ")
		}
		return "↳ " + aid
	}
	if tid, ok := trashedID(id); ok {
		if nb := m.trashedNotebook(tid); nb != nil {
			if nb.Parent != nil {
				return m.notebookName(trashedPrefix+*nb.Parent) + " / " + nb.Name
			}
			return "↳ " + nb.Name
		}
		return "↳ " + tid
	}
	nb := m.notebookOf(id)
	if nb == nil {
		nb = m.archivedNotebook(id) // as where a note is
	}
	if nb != nil {
		if nb.Parent != nil {
			return m.notebookName(*nb.Parent) + " / " + nb.Name
		}
		return nb.Name
	}
	return id
}

// kindAfter returns the kind in effect that notebook nb gets with kind, as
// the server decides: a sub notebook is private in a private parent, and
// takes the kind of its parent with inherit.
func (m Model) kindAfter(nb *gennotes.Notebook, kind string) string {
	if nb == nil || nb.Parent == nil {
		return kind
	}
	parent := "default"
	if p := m.notebookOf(*nb.Parent); p != nil {
		parent = p.Kind
	}
	if parent == "private" || kind == "inherit" {
		return parent
	}
	return kind
}

// notebookOf returns notebook id, or nil.
func (m Model) notebookOf(id string) *gennotes.Notebook {
	for _, nb := range m.notebooks {
		if nb.ID == id {
			return nb
		}
	}
	return nil
}

// trashedNotebook returns notebook id in the trash, or nil.
func (m Model) trashedNotebook(id string) *gennotes.TrashedNotebook {
	for _, nb := range m.trashed {
		if nb.ID == id {
			return nb
		}
	}
	return nil
}

// notebookLabel is the display name of a notebook filter followed by the icon
// of its kind.
func (m Model) notebookLabel(id string) string {
	if tid, ok := trashedID(id); ok {
		for _, nb := range m.trashed {
			if nb.ID == tid {
				if icon := kindIcon(nb.Kind); icon != "" {
					return m.notebookName(id) + " " + icon
				}
			}
		}
	}
	for _, nb := range slices.Concat(m.notebooks, m.archived) {
		if nb.ID == id {
			if icon := kindIcon(nb.Kind); icon != "" {
				return m.notebookName(id) + " " + icon
			}
		}
	}
	return m.notebookName(id)
}

func (m Model) renderFooter() string {
	switch m.prompt {
	case promptDelete:
		t := ""
		if m.toDelete != nil {
			t = m.toDelete.Title
		}
		if m.toDelete != nil && m.toDelete.Notebook == trashNotebook {
			return m.th.style(m.th.err).Render(" " + m.tr.t("prompt.deletePermanently", "title", t))
		}
		return m.th.style(m.th.warn).Render(" " + m.tr.t("prompt.trash", "title", t))
	case promptConflict:
		return m.th.style(m.th.warn).Render(" "+m.tr.t("prompt.conflict")) +
			m.keys([][2]string{{"o", "key.overwrite"}, {"e", "key.editAgain"}, {"d", "key.discardMine"}})
	case promptRename, promptAddNotebook, promptAsk:
		label := "prompt.name"
		switch m.prompt {
		case promptAddNotebook:
			label = "prompt.newNotebook"
			if m.addKind == "collab" {
				label = "prompt.newAINotebook"
			}
			if m.addParent != "" {
				return m.th.style(m.th.accent).Render(" "+m.tr.t("prompt.newSubNotebook", "parent", m.notebookName(m.addParent))+" ") + m.promptIn.View() + m.keys([][2]string{{"enter", "key.ok"}, {"esc", "key.cancel"}})
			}
		case promptAsk:
			label = "prompt.ask"
		}
		return m.th.style(m.th.accent).Render(" "+m.tr.t(label)+" ") + m.promptIn.View() + m.keys([][2]string{{"enter", "key.ok"}, {"esc", "key.cancel"}})
	case promptMark:
		return m.renderMarkPrompt()
	case promptLink:
		return m.th.style(m.th.accent).Render(" "+m.tr.t("prompt.copyLink")+" ") + m.keys([][2]string{{"u", "key.url"}, {"m", "key.markdownLink"}, {"esc", "key.cancel"}})
	case promptFind:
		st := m.findStatus()
		if st != "" {
			st = " " + m.th.style(m.th.dim).Render(st)
		}
		return m.th.style(m.th.accent).Render(" "+m.tr.t("prompt.find")+" ") + m.findIn.View() + st +
			m.keys([][2]string{{"enter/↓", "key.findNext"}, {"↑", "key.findPrev"}, {"esc", "key.close"}})
	case promptNotebookKind:
		name := ""
		if nb := m.selectedNotebook(); nb != nil {
			name = nb.Name
		}
		keys := [][2]string{{"d", "kind.default"}, {"c", "kind.collab"}, {"w", "kind.drop"}, {"p", "kind.private"}}
		if nb := m.selectedNotebook(); nb != nil && nb.Parent != nil {
			keys = append(keys, [2]string{"i", "kind.inherit"})
		}
		return m.th.style(m.th.accent).Render(" "+m.tr.t("prompt.kind", "name", name)) + m.keys(append(keys, [2]string{"esc", "key.cancel"}))
	case promptUnprivate, promptMoveNotebook:
		return m.th.style(m.th.warn).Render(" " + m.tr.t("prompt.unprivate"))
	case promptMovePrivate:
		return m.th.style(m.th.warn).Render(" " + m.tr.t("prompt.movePrivate"))
	case promptTrashNotebook:
		row := m.selectedRow()
		return m.th.style(m.th.warn).Render(" " + m.tr.t("prompt.trashNotebook", "name", m.notebookName(row.id), "n", row.count))
	case promptPurgeNotebook:
		row := m.selectedRow()
		return m.th.style(m.th.err).Render(" " + m.tr.t("prompt.purgeNotebook", "name", strings.TrimPrefix(m.notebookName(row.id), "↳ "), "n", row.count))
	case promptEmptyTrash:
		notes, notebooks := m.trashContents()
		return m.th.style(m.th.err).Render(" " + m.tr.t("prompt.emptyTrash", "n", notes, "m", notebooks))
	case promptDiscard:
		return m.th.style(m.th.warn).Render(" " + m.tr.t("prompt.discard"))
	case promptRetry:
		keys := m.keys([][2]string{{"e", "key.editAgain"}, {"d", "key.discard"}})
		reason := " " + m.tr.t("prompt.notSaved", "reason", m.failure)
		return m.th.style(m.th.warn).Render(ansi.Truncate(reason, max(10, m.width-ansi.StringWidth(keys)-1), "…")) + keys
	}
	var hints [][2]string
	if m.passkey != nil && m.prompt == promptNone {
		if m.passkey.device != nil {
			hints = append(hints, [2]string{"o", "key.openSignIn"})
		}
		hints = append(hints, [2]string{"q", "key.quit"})
		return m.withStatus(m.keys(hints))
	}
	switch m.focus {
	case focusSearch:
		hints = [][2]string{{"enter", "key.done"}, {"esc", "key.clear"}, {"↑↓", "key.move"}, {"tab", "key.filterMode"}}
		if m.filter {
			hints[len(hints)-1][1] = "key.searchMode"
		}
	case focusEdit:
		hints = [][2]string{{"ctrl+s", "key.save"}, {"esc", "key.cancel"}, {"tab/shift+tab", "key.field"}, {"ctrl+z/y", "key.undo"}}
		hints = m.zoomHint(hints, "ctrl+l")
	case focusPreview:
		hints = [][2]string{{"j/k", "key.scroll"}, {"space/b", "key.page"}, {"esc", "key.back"}, {"f", "key.find"}, {"e", "key.edit"}, {"E", "key.editor"}, {"y", "key.copy"}, {"Y", "key.link"}, {"M", "key.mark"}}
		if m.answerOn {
			hints = [][2]string{{"j/k", "key.scroll"}, {"space/b", "key.page"}, {"esc", "key.closeAnswer"}, {"?", "key.askAgain"}}
		}
		if m.showsSource() {
			hints = [][2]string{{"ctrl+s", "key.save"}, {"esc", "key.back"}, {"tab/shift+tab", "key.field"}, {"ctrl+z/y", "key.undo"}, {"ctrl+f", "key.find"}, {"ctrl+r", "key.peek"}}
			hints = m.zoomHint(hints, "ctrl+l")
			break
		}
		if m.peeking() {
			hints = m.zoomHint([][2]string{{"j/k", "key.scroll"}, {"space/b", "key.page"}, {"f", "key.find"}, {"p/ctrl+r/esc", "key.source"}}, "z")
			if len(m.matches) > 0 {
				hints = append(hints, [2]string{"ctrl+n/p", "key.match"})
			}
			break
		}
		if m.note != nil && !m.answerOn {
			hints = append(hints, [2]string{"v", sourceHint(m.source)})
		}
		hints = m.zoomHint(hints, "z")
		if len(m.matches) > 0 {
			hints = append(hints, [2]string{"ctrl+n/p", "key.match"})
		}
		hints = append(hints, [2]string{"q", "key.quit"})
	case focusNotebooks:
		hints = [][2]string{{"j/k", "key.notebook"}, {"enter", "key.notes"}, {"e", "key.rename"}, {"J/K", "key.reorder"}, {"m", "key.moveNotebook"}, {"a", "key.add"}, {"A", "key.addAI"}, {"s", "key.addSub"}, {"t", "key.kind"}, {"x", "key.archive"}, {"d", "key.delete"}, {"T", "key.tags"}, {"n", "key.newNote"}, {"q", "key.quit"}}
		if m.toMove != nil || m.nbToMove != nil {
			hints = [][2]string{{"j/k", "key.notebook"}, {"enter", "key.moveHere"}, {"esc", "key.cancel"}}
			break
		}
		if m.selectedRow().id == trashNotebook && !m.sideTags {
			hints = [][2]string{{"j/k", "key.notebook"}, {"enter", "key.notes"}, {"e", "key.rename"}, {"d", "key.emptyTrash"}, {"T", "key.tags"}, {"n", "key.newNote"}, {"q", "key.quit"}}
		}
		if _, ok := trashedID(m.selectedRow().id); ok && !m.sideTags {
			hints = [][2]string{{"j/k", "key.notebook"}, {"enter", "key.notes"}, {"u", "key.restore"}, {"d", "key.deletePermanently"}, {"T", "key.tags"}, {"q", "key.quit"}}
		}
		if id := m.selectedRow().id; inArchive(id) && !m.sideTags {
			hints = [][2]string{{"j/k", "key.notebook"}, {"enter", "key.notes"}}
			if nb := m.archivedNotebook(strings.TrimPrefix(id, archivePrefix)); nb != nil && nb.ArchivedAt != nil {
				hints = append(hints, [2]string{"x", "key.unarchive"})
			}
			hints = append(hints, [2]string{"T", "key.tags"}, [2]string{"n", "key.newNote"}, [2]string{"q", "key.quit"})
		}
		if m.sideTags {
			hints = [][2]string{{"j/k", "key.tag"}, {"enter", "key.notes"}, {"T", "key.notebooks"}, {"n", "key.newNote"}, {"q", "key.quit"}}
		}
	default:
		hints = [][2]string{{"j/k", "key.move"}, {"/", "key.search"}, {"?", "key.ask"}, {"enter", "key.open"}, {"e", "key.edit"}, {"n", "key.new"}, {"d", "key.delete"}, {"y", "key.copy"}, {"Y", "key.link"}, {"M", "key.mark"}, {"s", "key.sort"}}
		if m.inTrashedNotebook() {
			// The notes of a notebook in the trash are read only.
			hints = [][2]string{{"j/k", "key.move"}, {"/", "key.search"}, {"?", "key.ask"}, {"enter", "key.open"}, {"d", "key.deletePermanently"}, {"h", "key.notebooks"}}
		}
		if m.canReorder() {
			hints = append(hints, [2]string{"J/K", "key.reorder"})
		}
		if m.hasSource() {
			peek := "key.peek"
			if m.peek {
				peek = "key.source"
			}
			hints = append(hints, [2]string{"p", peek})
		}
		if m.note != nil && m.width >= narrowWidth {
			hints = append(hints, [2]string{"z", "key.zoom"})
		}
		hints = append(hints, [2]string{"v", sourceHint(m.source)})
		if m.answerOn {
			hints = append(hints, [2]string{"esc", "key.closeAnswer"})
		}
		if len(m.matches) > 0 {
			hints = append(hints, [2]string{"ctrl+n/p", "key.match"})
		}
		if m.note != nil && m.note.Notebook == trashNotebook {
			hints = append(hints, [2]string{"u", "key.restore"}, [2]string{"m", "key.moveTo"})
		}
		if n := m.note; n != nil && n.Notebook != trashNotebook {
			if notePinned(n) {
				hints = append(hints, [2]string{"P", "key.unpin"})
			} else {
				hints = append(hints, [2]string{"P", "key.pin"})
			}
		}
		if n := m.note; n != nil && n.Notebook != trashNotebook && m.archivedNotebook(n.Notebook) == nil {
			if n.ArchivedAt != nil {
				hints = append(hints, [2]string{"x", "key.unarchive"})
			} else {
				hints = append(hints, [2]string{"x", "key.archive"})
			}
		}
		if !m.computeLayout().showNotebooks {
			if m.sideTags {
				hints = append(hints, [2]string{"[ ]", "key.tag"}, [2]string{"T", "key.notebooks"})
			} else {
				hints = append(hints, [2]string{"[ ]", "key.notebook"}, [2]string{"T", "key.tags"})
			}
		}
		hints = append(hints, [2]string{"q", "key.quit"})
	}
	return m.withStatus(m.keys(hints))
}

// withStatus puts the status on the right of the key hints left.
func (m Model) withStatus(left string) string {
	if m.status == "" {
		return left
	}
	c := m.th.dim
	switch m.statusK {
	case statusWarn:
		c = m.th.warn
	case statusError:
		c = m.th.err
	}
	status := m.th.style(c).Render(m.status) + " "
	gap := m.width - ansi.StringWidth(left) - ansi.StringWidth(status)
	if gap < 2 {
		return ansi.Truncate(" "+status, m.width, "…")
	}
	return left + strings.Repeat(" ", gap) + status
}

func (m Model) keys(hints [][2]string) string {
	var b strings.Builder
	for _, h := range hints {
		b.WriteString(" " + lipgloss.NewStyle().Bold(true).Foreground(m.th.accent).Render(h[0]) + " " + m.th.style(m.th.dim).Render(m.tr.t(h[1])) + " ")
	}
	return b.String()
}

// box draws a rounded border with a title around lines, herdr style.
func (m Model) box(title string, lines []string, w, h int, focused bool) string {
	bc := m.th.style(m.th.border)
	tc := m.th.style(m.th.dim)
	if focused {
		bc = m.th.style(m.th.accent)
		tc = lipgloss.NewStyle().Bold(true).Foreground(m.th.accent)
	}
	innerW := max(0, w-2)
	t := " " + ansi.Truncate(title, max(0, innerW-4), "…") + " "
	rest := max(0, innerW-1-ansi.StringWidth(t))
	out := make([]string, 0, h)
	out = append(out, bc.Render("╭─")+tc.Render(t)+bc.Render(strings.Repeat("─", rest)+"╮"))
	for i := 0; i < h-2; i++ {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		out = append(out, bc.Render("│")+pad(line, innerW)+bc.Render("│"))
	}
	out = append(out, bc.Render("╰"+strings.Repeat("─", innerW)+"╯"))
	return strings.Join(out, "\n")
}

// pad truncates or pads s to exactly w cells.
func pad(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

// padHighlight renders s in st, with the runes in spans in hl, truncated or
// padded to width w.
func padHighlight(s string, spans []*gennotes.TextRange, st, hl lipgloss.Style, w int) string {
	if len(spans) == 0 {
		return st.Render(pad(s, w))
	}
	rs := []rune(s)
	if ansi.StringWidth(s) > w {
		width := 0
		for i, r := range rs {
			width += ansi.StringWidth(string(r))
			if width > w-1 {
				rs = append(rs[:i:i], '…')
				break
			}
		}
	}
	var sb strings.Builder
	at := func(i int) bool {
		for _, sp := range spans {
			if sp.Start <= i && i < sp.End {
				return true
			}
		}
		return false
	}
	for i := 0; i < len(rs); {
		j, in := i+1, at(i)
		for j < len(rs) && at(j) == in {
			j++
		}
		if in {
			sb.WriteString(hl.Render(string(rs[i:j])))
		} else {
			sb.WriteString(st.Render(string(rs[i:j])))
		}
		i = j
	}
	if gap := w - ansi.StringWidth(string(rs)); gap > 0 {
		sb.WriteString(st.Render(strings.Repeat(" ", gap)))
	}
	return sb.String()
}

// shiftRanges moves rs past prefix, which is put in front of the text.
func shiftRanges(rs []*gennotes.TextRange, prefix string) []*gennotes.TextRange {
	n := len([]rune(prefix))
	res := make([]*gennotes.TextRange, len(rs))
	for i, r := range rs {
		res[i] = &gennotes.TextRange{Start: r.Start + n, End: r.End + n}
	}
	return res
}

func tagList(tags []string) string {
	return "#" + strings.Join(tags, " #")
}

func formatTime(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.Local().Format("2006-01-02 15:04")
}

// renderSignIn tells how to sign in while the server requires a passkey,
// across the width of the screen, so that the URL fits.
func (m Model) renderSignIn(w, h int) string {
	innerW := max(0, w-2)
	lines := []string{""}
	for _, l := range m.passkeyLines() {
		if l.code {
			// Not wrapped, so that it is copied whole; o opens the URL
			// anyway when it is cut at the border.
			lines = append(lines, "   "+m.th.style(m.th.accent).Render(l.text))
			continue
		}
		for _, wl := range wrapText(l.text, innerW-2) {
			if l.style != nil {
				wl = l.style.Render(wl)
			}
			lines = append(lines, " "+wl)
		}
	}
	return m.box(m.tr.t("pane.signIn"), lines, w, h, true)
}

// guideLine is a line of the guide in the note list: text, wrapped to the
// pane, or code, such as a URL or a command, which is not.
type guideLine struct {
	text  string
	code  bool
	style *lipgloss.Style // of the text, applied after wrapping it
}

// passkeyLines tells how to sign in while the server requires a passkey:
// approve the request of the device flow in the web UI.
func (m Model) passkeyLines() []guideLine {
	text := func(s string) guideLine { return guideLine{text: s} }
	styled := func(c color.Color, s string) guideLine {
		st := m.th.style(c)
		return guideLine{text: s, style: &st}
	}
	code := func(s string) guideLine { return guideLine{text: s, code: true} }
	lines := []guideLine{styled(m.th.warn, m.tr.t("passkey.required")), text("")}
	switch g := m.passkey; {
	case !g.registered:
		lines = append(lines, text(m.tr.t("passkey.register")), code("ebira auth passkey"))
	case g.device == nil:
		lines = append(lines, text(m.tr.t("passkey.starting")))
	default:
		lines = append(lines,
			text(m.tr.t("passkey.device")), code(g.device.VerificationURI),
			styled(m.th.dim, m.tr.t("passkey.open")), text(""),
			text(m.tr.t("passkey.code")), code(g.device.UserCode), text(""),
			styled(m.th.dim, m.tr.t("passkey.waiting")))
	}
	return append(lines, text(""), text(m.tr.t("passkey.none")), code("ebira server restart -auth=none"))
}

// wrapText wraps the plain text s to width w: at spaces, or anywhere in text
// with wide characters, such as Japanese, which has no spaces between words.
// There a character that does not begin a line, such as a comma or a closing
// bracket, takes the last character of the line before with it.
func wrapText(s string, w int) []string {
	if ansi.StringWidth(s) <= w {
		return []string{s}
	}
	if ansi.StringWidth(s) == len([]rune(s)) {
		return strings.Split(ansi.Wrap(s, w, " "), "\n")
	}
	var lines []string
	var cur []rune
	curW := 0
	for _, r := range s {
		rw := ansi.StringWidth(string(r))
		if curW+rw > w && len(cur) > 0 {
			next := []rune{}
			if strings.ContainsRune(noLineStart, r) && len(cur) > 1 {
				next = append(next, cur[len(cur)-1])
				cur = cur[:len(cur)-1]
			}
			lines = append(lines, string(cur))
			cur, curW = next, ansi.StringWidth(string(next))
		}
		cur = append(cur, r)
		curW += rw
	}
	return append(lines, string(cur))
}

// noLineStart are the characters that do not begin a line in Japanese text.
const noLineStart = "、。，．,.)）」』】〉》・ー：；:;？！?!ぁぃぅぇぉっゃゅょゎァィゥェォッャュョヮ"

// zoomHint adds the hint of key, which zooms the document pane or ends the
// zoom, when the terminal is wide enough for it.
func (m Model) zoomHint(hints [][2]string, key string) [][2]string {
	switch {
	case m.zoom:
		return append(hints, [2]string{key, "key.unzoom"})
	case m.width >= narrowWidth:
		return append(hints, [2]string{key, "key.zoom"})
	}
	return hints
}
