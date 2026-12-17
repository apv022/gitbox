package main

import (
	"html"
	"html/template"
	"strings"
)

// renderMarkdown intentionally supports a small block subset. No user text
// becomes markup, and links/images are left as text rather than loaded.
func renderMarkdown(src string) template.HTML {
	var out strings.Builder
	var open string
	write := func(s string) { out.WriteString(s) }
	escaped := func(s string) { write(html.EscapeString(s)) }
	close := func() {
		switch open {
		case "p":
			write("</p>")
		case "ul":
			write("</ul>")
		case "code":
			write("</code></pre>")
		}
		open = ""
	}
	for line := range strings.SplitSeq(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		if open == "code" {
			if strings.TrimSpace(line) == "```" {
				close()
				continue
			}
			escaped(line)
			write("\n")
			continue
		}
		if strings.HasPrefix(line, "```") {
			close()
			open = "code"
			write("<pre><code>")
			continue
		}
		if strings.TrimSpace(line) == "" {
			close()
			continue
		}
		prefix, heading, ok := strings.Cut(line, " ")
		if ok && len(prefix) >= 1 && len(prefix) <= 6 && strings.Trim(prefix, "#") == "" {
			close()
			// The page already provides its title and section headings.
			tag := []string{"h3", "h4", "h5", "h6", "h6", "h6"}[len(prefix)-1]
			write("<" + tag + ">")
			escaped(heading)
			write("</" + tag + ">")
			continue
		}
		if s, ok := strings.CutPrefix(line, "- "); ok {
			if open != "ul" {
				close()
				open = "ul"
				write("<ul>")
			}
			write("<li>")
			escaped(s)
			write("</li>")
			continue
		}
		if open != "p" {
			close()
			open = "p"
			write("<p>")
		} else {
			write("\n")
		}
		escaped(line)
	}
	close()
	return template.HTML(out.String())
}
