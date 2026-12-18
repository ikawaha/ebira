// Package htmltext takes the text out of an HTML document, for the search
// index and for views that cannot show HTML, such as the TUI.
package htmltext

import (
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// skipped are the elements whose content is not text people read.
var skipped = map[string]bool{"script": true, "style": true, "template": true, "noscript": true}

// blocks are the elements that start and end a line of their own. The text
// elements of SVG are among them, so that labels of a figure do not run into
// each other.
var blocks = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "br": true,
	"caption": true, "dd": true, "details": true, "dialog": true, "div": true, "dl": true,
	"dt": true, "fieldset": true, "figcaption": true, "figure": true, "footer": true,
	"form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "li": true, "main": true, "nav": true, "ol": true,
	"p": true, "pre": true, "section": true, "summary": true, "table": true,
	"td": true, "th": true, "tr": true, "ul": true, "body": true, "html": true,
	"head": true, "title": true, "svg": true, "text": true, "desc": true,
}

// attrs are the attributes whose values are text people read.
var attrs = map[string]bool{"alt": true, "title": true, "aria-label": true}

// Extract returns the text of an HTML document: its text, with the values of
// alt, title and aria-label, without scripts, styles, templates and comments.
// Elements of blocks go on lines of their own; spaces in a line are folded
// into one, and empty lines are dropped. It reads the document as tokens,
// without building a tree, so that it takes time in proportion to the
// document however deep or broken it is.
func Extract(doc string) string {
	var w writer
	z := html.NewTokenizer(strings.NewReader(doc))
	skip := 0
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return w.String()
		case html.TextToken:
			if skip == 0 {
				w.text(string(z.Text()))
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			if skipped[tag] {
				if tt == html.StartTagToken {
					skip++
				}
				continue
			}
			if skip > 0 {
				continue
			}
			if blocks[tag] {
				w.newline()
			}
			for hasAttr {
				var k, v []byte
				k, v, hasAttr = z.TagAttr()
				if attrs[string(k)] {
					w.text(" " + string(v) + " ")
				}
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if skipped[tag] {
				if skip > 0 {
					skip--
				}
				continue
			}
			if skip == 0 && blocks[tag] {
				w.newline()
			}
		}
	}
}

// writer collects text, folding spaces and dropping empty lines.
type writer struct {
	b     strings.Builder
	space bool // a space is waiting to be written before the next word
}

func (w *writer) text(s string) {
	for _, r := range s {
		if unicode.IsSpace(r) {
			w.space = true
			continue
		}
		if w.space && w.b.Len() > 0 && !w.atLineStart() {
			w.b.WriteByte(' ')
		}
		w.space = false
		w.b.WriteRune(r)
	}
}

func (w *writer) newline() {
	w.space = false
	if w.b.Len() > 0 && !w.atLineStart() {
		w.b.WriteByte('\n')
	}
}

func (w *writer) atLineStart() bool {
	s := w.b.String()
	return s == "" || s[len(s)-1] == '\n'
}

// String returns the text without the newline at the end.
func (w *writer) String() string { return strings.TrimRight(w.b.String(), "\n") }
