package runner

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// Drafts are disposable. Only a structured summary can appear in the UI.
// Never forward raw provider output, reasoning, tool calls or patch fields.
func ValidDraft(s string) bool {
	return len(s) > 0 && len(s) <= 16<<10 && utf8.ValidString(s) && safeText(s)
}

type previewStream struct {
	provider string
	publish  func(string)
	offset   int
	active   bool
	index    int
	input    strings.Builder
	last     string
	next     time.Time
}

func (p *previewStream) observe(data []byte) {
	for {
		line, _, ok := bytes.Cut(data[p.offset:], []byte("\n"))
		if !ok {
			return
		}
		p.offset += len(line) + 1
		p.event(line)
	}
}

func (p *previewStream) event(line []byte) {
	var msg struct {
		Type  string
		Item  struct{ Type, Text string }
		Event struct {
			Type  string
			Index int
			Block struct{ Type, Name string } `json:"content_block"`
			Delta struct {
				Type string
				JSON string `json:"partial_json"`
			}
		}
	}
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	var text string
	if p.provider == "claude" {
		if msg.Type != "stream_event" {
			return
		}
		e := msg.Event
		switch e.Type {
		case "content_block_start":
			p.active = e.Block.Type == "tool_use" && e.Block.Name == "StructuredOutput"
			p.index = e.Index
			p.input.Reset()
			return
		case "content_block_delta":
			if !p.active || e.Index != p.index || e.Delta.Type != "input_json_delta" {
				return
			}
			if p.input.Len()+len(e.Delta.JSON) > 64<<10 {
				p.active = false
				return
			}
			p.input.WriteString(e.Delta.JSON)
		case "content_block_stop":
			if !p.active || e.Index != p.index {
				return
			}
			p.active = false
		default:
			return
		}
		if p.active && time.Now().Before(p.next) {
			return
		}
		p.next = time.Now().Add(250 * time.Millisecond)
		text = summaryPrefix(p.input.String())
	} else if p.provider == "codex" && msg.Type == "item.completed" && msg.Item.Type == "agent_message" {
		var a answer
		if json.Unmarshal([]byte(msg.Item.Text), &a) != nil {
			return
		}
		text = a.Summary
	}
	if text != p.last && ValidDraft(text) {
		p.last = text
		p.publish(text)
	}
}

// Decode only the first field. Incomplete strings are cut at a word boundary
// and re-decoded as JSON so an escaped quote cannot expose a following field.
func summaryPrefix(raw string) string {
	d := json.NewDecoder(strings.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	if key, err := d.Token(); err != nil || key != "summary" {
		return ""
	}
	offset := d.InputOffset()
	var s string
	if d.Decode(&s) == nil {
		return s
	}
	rest := strings.TrimSpace(raw[offset:])
	if !strings.HasPrefix(rest, ":") {
		return ""
	}
	rest = strings.TrimSpace(rest[1:])
	i := strings.LastIndexByte(rest, ' ')
	if i <= 0 || json.Unmarshal([]byte(rest[:i]+`"`), &s) != nil {
		return ""
	}
	return s
}
