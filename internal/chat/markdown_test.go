package chat

import (
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestMarkdown(t *testing.T) {
	const response = "## Summary\n\n**Important** and `inline`\n\n- one\n- two\n\n```go\nprintln(\"**literal**\")\n```\n\n| Item | Count |\n| --- | --- |\n| Apple | 2 |"
	reply := line{label: "claude", text: response}
	for _, width := range []int{76, 38} {
		rendered := reply.body(width)
		text := ansi.Strip(rendered)
		for _, row := range strings.Split(text, "\n") {
			if ansi.StringWidth(row) > width {
				t.Fatalf("line wider than %d: %q", width, row)
			}
		}
		if !strings.Contains(rendered, "\x1b[") || strings.Contains(text, "##") || strings.Contains(text, "**Important**") || !strings.Contains(text, "**literal**") || !strings.Contains(text, "Apple") || reply.text != response {
			t.Fatal(text)
		}
	}
	reply.label = "You"
	if reply.body(38) != response {
		t.Fatal("user input changed")
	}
}

func TestMarkdownControls(t *testing.T) {
	got := onlyStyles("text\x1b]52;c;abc\a\x1b[2J\x1b[1mbold\x1b[0m")
	if got != "text\x1b[1mbold\x1b[0m" {
		t.Fatalf("%q", got)
	}
}
