package runner

import (
	"strings"
	"testing"
)

func TestDraftStream(t *testing.T) {
	var got []string
	b := limitedBuffer{stream: previewStream{provider: "claude", publish: func(s string) { got = append(got, s) }}}
	lines := []string{
		`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"StructuredOutput"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"ignore"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"summary\":\"Hello wor"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"ld\",\"old\":\"not for display\"}"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":1}}`,
		`{"type":"result","subtype":"success","structured_output":{"summary":"Final"}}`,
	}
	for _, line := range lines {
		for _, c := range []byte(line + "\n") {
			if _, err := b.Write([]byte{c}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if strings.Join(got, "|") != "Hello|Hello world" {
		t.Fatal(got)
	}
	a, _, err := parse("claude", b.buf.Bytes())
	if err != nil || a.Summary != "Final" {
		t.Fatal(a, err)
	}
}

func TestDraftFilter(t *testing.T) {
	for _, s := range []string{"token=dummy", "hello\x1b[1m", strings.Repeat("a", 16385), "", "alice@example.invalid"} {
		if ValidDraft(s) {
			t.Fatal("invalid draft accepted")
		}
	}
	var got []string
	p := previewStream{provider: "codex", publish: func(s string) { got = append(got, s) }}
	p.observe([]byte(`{"type":"item.completed","item":{"type":"reasoning","text":"hidden"}}
{"type":"item.completed","item":{"type":"agent_message","text":"{\"summary\":\"ok\",\"new\":\"private\"}"}}
`))
	if strings.Join(got, "|") != "ok" {
		t.Fatal(got)
	}
}
