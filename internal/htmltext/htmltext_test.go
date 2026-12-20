package htmltext

import (
	"strings"
	"testing"
	"time"
)

func TestExtract(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"text and blocks", `<!DOCTYPE html><html><body><h1>認証</h1><p>流れ  の  説明</p></body></html>`, "認証\n流れ の 説明"},
		{"drops script and style", `<style>.secret{}</style><script>var hidden=1</script><p>見える</p>`, "見える"},
		{"svg text", `<svg><text>トークン</text><text>更新</text></svg>`, "トークン\n更新"},
		{"attributes", `<img alt="図の説明"><span title="補足">本文</span>`, "図の説明 補足 本文"},
		{"entities", `<p>a &amp; b &lt;c&gt;</p>`, "a & b <c>"},
		{"inline", `<p>ab<b>cd</b> ef</p>`, "abcd ef"},
		{"comments and templates", `<p>a<!-- hidden --></p><template><p>hidden</p></template><noscript>hidden</noscript>`, "a"},
		{"br", `a<br>b`, "a\nb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Extract(tt.in); got != tt.want {
				t.Errorf("Extract(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestExtractHostile(t *testing.T) {
	in := `<div><p>前<script>var s="</p><p>hidden"</script><style>/*</style>*/.secret{}</style><svg><![CDATA[x]]></svg>` +
		strings.Repeat("<div>", 10000) + `<p>後ろ`
	got := Extract(in)
	if strings.Contains(got, "hidden") || !strings.Contains(got, "後ろ") || !strings.Contains(got, "前") {
		t.Errorf("Extract = %q", got)
	}
	// A comment of CSS closed by a later style tag: the text after the first
	// closing tag is text of the page, as browsers read it.
	if strings.Contains(got, "/*") {
		t.Errorf("Extract kept the style: %q", got)
	}
	for _, in := range []string{"<", "<p", "<script>", "</p></p></div>", "<a title=", "&", "<svg><text>"} {
		_ = Extract(in)
	}
}

func TestExtractEmptyAndLarge(t *testing.T) {
	if got := Extract(""); got != "" {
		t.Errorf("Extract(\"\") = %q", got)
	}
	in := strings.Repeat("<p>word</p>", 450000) // about 5MB
	start := time.Now()
	got := Extract(in)
	if !strings.HasPrefix(got, "word\nword") {
		t.Errorf("Extract = %q...", got[:min(len(got), 20)])
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Extract took %v", d)
	}
}
