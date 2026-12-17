package main

import (
	"strings"
	"testing"
)

func TestRenderMarkdown(t *testing.T) {
	source := "# <script>\r\n\r\n- item\n- ![load](https://example.test)\n\n```html\n<img src=x onerror=x>\n```\n\n<a href=javascript:x> &"
	got := string(renderMarkdown(source))
	for _, want := range []string{"<h3>&lt;script&gt;</h3>", "<ul><li>item</li>", "![load](https://example.test)", "<pre><code>&lt;img", "<p>&lt;a href=javascript:x&gt; &amp;</p>"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	for _, forbidden := range []string{"<script", "<img", "<a href", "<iframe"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("unsafe markup %q in %s", forbidden, got)
		}
	}
}
