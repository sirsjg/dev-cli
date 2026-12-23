package runner

import (
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"strings"
	"testing"
)

func TestAdapters(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) {
			data := "first\nTODO\nlast\n"
			in := api.Input{Task: api.Task{Provider: provider, Mode: "patch"}, Files: []api.File{{Path: "code/a.go", Data: data, SHA: api.Hash([]byte(data))}}}
			edit := api.Edit{Path: "code/a.go", Old: "TODO\n", New: "DONE\n"}
			proposal := api.Result{Tool: provider + "/1.2.3", Summary: "changed", Edit: &edit}
			r, e := Rebuild(in, 1, proposal)
			if e != nil || !strings.Contains(r.Diff, "+DONE") {
				t.Fatal(r, e)
			}
			if e = artifact.CheckPatch(context.Background(), in.Files, r.Diff); e != nil {
				t.Fatal(e)
			}
			for _, bad := range []api.Edit{{Path: "../escape", Old: edit.Old, New: edit.New}, {Path: edit.Path, Old: "missing\n", New: edit.New}, {Path: edit.Path, Old: edit.Old, New: "token=secret\n"}} {
				proposal.Edit = &bad
				if _, e = Rebuild(in, 1, proposal); e == nil {
					t.Fatal("bad edit accepted")
				}
			}
			proposal.Edit = nil
			proposal.Summary = "\x1b[31m"
			in.Task.Mode = "review"
			if _, e = Rebuild(in, 1, proposal); e == nil {
				t.Fatal("terminal escape printed")
			}
		})
	}
}
func TestRejectErrors(t *testing.T) {
	for provider, data := range map[string]string{"claude": `{"type":"result","subtype":"success","is_error":true,"structured_output":{"summary":"bad"}}`, "codex": `{"type":"turn.failed"}`} {
		if _, _, e := parse(provider, []byte(data)); e == nil {
			t.Fatal(provider)
		}
	}
}
func TestRequireOptIn(t *testing.T) {
	for _, args := range [][]string{{"--provider", "codex", "--jobs", "1"}, {"--provider", "claude", "--use-local-login"}} {
		if e := Share(context.Background(), args); e == nil || !strings.Contains(e.Error(), "requires") {
			t.Fatal(e)
		}
	}
}
