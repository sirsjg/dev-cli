package chat

import (
	"regexp"
	"strings"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/styles"
	"github.com/charmbracelet/x/ansi"
)

// Keep raw responses for history. Reuse the formatted text until a resize.
type renderedReply struct {
	width int
	body  string
}

func (l *line) body(width int) string {
	if l.label != "codex" && l.label != "claude" {
		return l.text
	}
	if l.rendered.width != width {
		l.rendered = renderedReply{width, markdown(l.text, width)}
	}
	return l.rendered.body
}

func markdown(text string, width int) string {
	style := styles.DarkStyleConfig
	style.Document.Margin = new(uint)
	style.Document.Color = nil
	style.Document.BlockPrefix = ""
	style.Document.BlockSuffix = ""
	style.H2.Prefix = ""
	style.H3.Prefix = ""
	style.H4.Prefix = ""
	style.H5.Prefix = ""
	style.H6.Prefix = ""
	mint, ink, lilac := "#68DCC8", "#102431", "#BAA4FF"
	style.Heading.Color = &mint
	style.H1.BackgroundColor = &mint
	style.H1.Color = &ink
	style.Code.Color = &lilac
	r, err := glamour.NewTermRenderer(glamour.WithStyles(style), glamour.WithWordWrap(max(32, width-2)), glamour.WithTableWrap(true), glamour.WithPreservedNewLines())
	if err != nil {
		return text
	}
	body, err := r.Render(text)
	if err != nil || strings.TrimSpace(ansi.Strip(body)) == "" {
		return text
	}
	// Glamour pads to the configured width. Drop that padding before the
	// viewport wraps the reply or appends the live cursor.
	lines := strings.Split(onlyStyles(body), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

var sgr = regexp.MustCompile("^\\x1b\\[[0-9;:]*m$")

// Markdown entities and links can introduce new controls after input
// sanitization. Allow only graphic styling, never terminal commands.
func onlyStyles(s string) string {
	var out strings.Builder
	var state byte
	for len(s) > 0 {
		seq, _, n, next := ansi.DecodeSequence(s, state, nil)
		if n == 0 {
			break
		}
		if strings.HasPrefix(seq, "\x1b") {
			if sgr.MatchString(seq) {
				out.WriteString(seq)
			}
		} else if len(seq) == 1 && seq[0] >= 32 && seq[0] < 127 {
			out.WriteString(seq)
		} else {
			out.WriteString(safe(seq))
		}
		s, state = s[n:], next
	}
	return out.String()
}
