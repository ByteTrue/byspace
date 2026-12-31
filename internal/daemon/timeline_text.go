package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	md "github.com/ByteTrue/byspace/third_party/rsc-markdown"
)

// Match the client's 120 UTF-16 unit budget without splitting a surrogate pair.
func promptPreview(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	units, cut := 0, 0
	for i, r := range text {
		if units < 120 {
			cut = i
		}
		units += utf16.RuneLen(r)
		if units > 120 {
			return text[:cut] + "…"
		}
	}
	return text
}

// ECMAScript /iu uses Unicode simple folding, not lowercasing (notably for
// final sigma, long s and dotted I). Only the timeline matcher uses this key.
func timelineKey(text string) string {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r)
	})
	return strings.Map(func(r rune) rune {
		if r < 128 {
			if r >= 'a' && r <= 'z' {
				return r - 'a' + 'A'
			}
			return r
		}
		key := r
		for other := unicode.SimpleFold(r); other != r; other = unicode.SimpleFold(other) {
			key = min(key, other)
		}
		return key
	}, strings.Join(fields, " "))
}

// The reference projects plain messages within a 256 KiB serialized item
// budget. Only shorten the search copy, never the stored text or prompt index.
func searchPrefix(item result, text string) string {
	const budget = 256 << 10
	meta := maps.Clone(item)
	meta["text"] = ""
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(meta) != nil {
		return ""
	}
	available := budget - (buf.Len() - 1)
	if available <= 0 {
		return ""
	}
	// JSON string content bytes (excluding quotes).
	size := func(r rune) int {
		switch r {
		case '"', '\\', '\b', '\f', '\n', '\r', '\t':
			return 2
		}
		if r < 32 {
			return 6
		}
		return utf8.RuneLen(r)
	}
	total := 0
	for _, r := range text {
		total += size(r)
	}
	if total <= available {
		return text
	}
	marker := func(n int) string {
		if n < 1024 {
			return fmt.Sprintf("…[truncated %d B]", n)
		}
		if n < 1<<20 {
			return fmt.Sprintf("…[truncated %.1f KB]", float64(n)/1024)
		}
		return fmt.Sprintf("…[truncated %.1f MB]", float64(n)/(1<<20))
	}
	suffix := marker(total)
	if available < len(suffix) {
		return ""
	}
	if strings.HasPrefix(text, "data:") {
		return suffix
	}
	used := 0
	for i, r := range text {
		if used+size(r) > available-len(suffix) {
			return text[:i] + marker(total-used)
		}
		used += size(r)
	}
	return text
}

// Read only the visible text nodes. No HTML output, image content, link
// destinations, titles, or code execution. Plain angle-bracket text stays
// visible as in markdown-it with html:false.
func appendVisible(out *strings.Builder, nodes []md.Inline) {
	for _, node := range nodes {
		switch n := node.(type) {
		case *md.Plain:
			out.WriteString(n.Text)
		case *md.Escaped:
			out.WriteString(n.Text)
		case *md.Code:
			out.WriteString(n.Text)
		case *md.AutoLink:
			out.WriteString(n.Text)
		case *md.HardBreak, *md.SoftBreak:
			out.WriteByte('\n')
		case *md.Strong:
			appendVisible(out, n.Inner)
		case *md.Emph:
			appendVisible(out, n.Inner)
		case *md.Link:
			appendVisible(out, n.Inner)
		case *md.Del:
			// markdown-it requires two tildes for strikethrough.
			if n.Marker == "~" {
				out.WriteByte('~')
			}
			appendVisible(out, n.Inner)
			if n.Marker == "~" {
				out.WriteByte('~')
			}
		}
	}
}

func markdownMatches(text, query string) int {
	// The parser pads short table rows to the width of the header. Bound
	// even the worst-case number of padded cells for a sparse message.
	lines, width := 0, 0
	for line := range strings.SplitSeq(text, "\n") {
		lines++
		width = max(width, strings.Count(line, "|")+1)
	}
	parser := md.Parser{Table: width <= 65536/max(1, lines), Strikethrough: true}
	total := 0
	count := func(s string) { total += strings.Count(timelineKey(s), query) }
	inline := func(t *md.Text) {
		var b strings.Builder
		appendVisible(&b, t.Inline)
		count(b.String())
	}
	var visit func([]md.Block)
	visit = func(blocks []md.Block) {
		for _, block := range blocks {
			switch n := block.(type) {
			case *md.Text:
				inline(n)
			case *md.Paragraph:
				inline(n.Text)
			case *md.Heading:
				inline(n.Text)
			case *md.Quote:
				visit(n.Blocks)
			case *md.List:
				visit(n.Items)
			case *md.Item:
				visit(n.Blocks)
			case *md.CodeBlock:
				count(strings.Join(n.Text, "\n"))
			case *md.Table:
				for _, cell := range n.Header {
					inline(cell)
				}
				for _, row := range n.Rows {
					for _, cell := range row {
						inline(cell)
					}
				}
			}
		}
	}
	visit(parser.Parse(text).Blocks)
	return total
}
