package tui

import gennotes "github.com/ikawaha/ebira/gen/notes"

// bodyFormatHTML is the body_format of an HTML note.
const bodyFormatHTML = "html"

// bodyLocked reports whether the body of note n is not in Markdown, so that
// the TUI shows it without editing it: an HTML note, or one of a format it
// does not know.
func bodyLocked(n *gennotes.Note) bool {
	return n != nil && n.BodyFormat != nil && *n.BodyFormat != "markdown"
}

// isHTMLNote reports whether note n is an HTML note.
func isHTMLNote(n *gennotes.Note) bool {
	return n != nil && n.BodyFormat != nil && *n.BodyFormat == bodyFormatHTML
}
