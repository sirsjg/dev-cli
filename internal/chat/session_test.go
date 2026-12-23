package chat

import (
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"devpool/internal/runner"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func fixture(t *testing.T) (workspace, api.Task) {
	t.Helper()
	ctx := t.Context()
	t.Setenv("POOL_HOME", t.TempDir())
	t.Setenv("DEV_USER", "alice")
	dir := t.TempDir()
	sub := filepath.Join(dir, "pkg")
	if e := os.Mkdir(sub, 0700); e != nil {
		t.Fatal(e)
	}
	for file, data := range map[string]string{"pkg/file.txt": "before\nTODO\nafter\n", "other": "outside\n"} {
		if e := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, args := range [][]string{{"init", "-b", "main"}, {"add", "."}, {"-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-m", "test"}} {
		if _, e := artifact.Git(ctx, dir, args...); e != nil {
			t.Fatal(e)
		}
	}
	w, e := openWorkspace(ctx, sub)
	if e != nil {
		t.Fatal(e)
	}
	if len(w.files) != 1 || w.files[0] != "pkg/file.txt" {
		t.Fatal(w)
	}
	if _, e = w.resolve([]string{"../other"}); e == nil {
		t.Fatal("escaped current folder")
	}
	files, e := w.resolve([]string{"file.txt"})
	if e != nil {
		t.Fatal(e)
	}
	return w, api.Task{Repo: "orders-api", Mode: "patch", Worker: "bob", Provider: "fake", Commit: w.head, Paths: files, Timeout: 30, Prompt: "fix it"}
}

func TestApplyUndo(t *testing.T) {
	w, task := fixture(t)
	ctx := t.Context()
	in, e := artifact.Snapshot(ctx, w.root, task)
	if e != nil {
		t.Fatal(e)
	}
	result, e := runner.Fake(in, 1)
	if e != nil {
		t.Fatal(e)
	}
	patch, e := proposed(result)
	if e != nil {
		t.Fatal(e)
	}
	c, e := w.edit(ctx, patch, false)
	if e != nil {
		t.Fatal(e)
	}
	if c[0].before == c[0].after || w.check(ctx, true) == nil {
		t.Fatal("expected local change")
	}
	if _, e = w.edit(ctx, c, true); e != nil {
		t.Fatal(e)
	}
	if e = w.check(ctx, true); e != nil {
		t.Fatal(e)
	}
	c, e = w.edit(ctx, patch, false)
	if e != nil {
		t.Fatal(e)
	}
	name := filepath.Join(w.root, c[0].path)
	if e = os.WriteFile(name, []byte("someone else's work"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = w.edit(ctx, c, true); e == nil {
		t.Fatal("undid someone else's work")
	}
	if b, _ := os.ReadFile(name); string(b) != "someone else's work" {
		t.Fatal("lost changes")
	}
}

func TestBrokerTurn(t *testing.T) {
	w, task := fixture(t)
	in, e := artifact.Snapshot(t.Context(), w.root, task)
	if e != nil {
		t.Fatal(e)
	}
	r, e := runner.Fake(in, 1)
	if e != nil {
		t.Fatal(e)
	}
	for _, scenario := range []string{"ok", "cancel", "mismatch", "tamper"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var submitted, cancelled atomic.Bool
			j := api.Job{ID: "job_1", Worker: task.Worker, Attempt: 1, Commit: w.head, Digest: api.Digest(r)}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				enc := json.NewEncoder(w)
				switch req.URL.Path {
				case "/v1/workers":
					p := "fake"
					if scenario == "mismatch" {
						p = "claude"
					}
					enc.Encode([]api.Status{{Owner: "bob", Provider: p, State: "Sharing"}})
				case "/v1/jobs":
					submitted.Store(true)
					enc.Encode(j)
				case "/v1/jobs/job_1/events":
					state := "succeeded"
					if scenario == "cancel" {
						state = "running"
					}
					enc.Encode(api.Events{State: state, Events: []api.Event{{Kind: state}}})
				case "/v1/jobs/job_1/cancel":
					cancelled.Store(true)
					enc.Encode(j)
				case "/v1/jobs/job_1":
					enc.Encode(j)
				case "/v1/jobs/job_1/result":
					reply := r
					if scenario == "tamper" {
						reply.Diff += "extra"
					}
					enc.Encode(reply)
				default:
					t.Errorf("unexpected route %s", req.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			out := runTurn(ctx, api.Client{URL: srv.URL}, w, task, func(p progress) {
				if p.State == "running" {
					cancel()
				}
			})
			if scenario == "ok" {
				if out.err != nil || out.result.Diff != r.Diff {
					t.Fatal(out.err)
				}
			} else if out.err == nil {
				t.Fatal("unexpected success")
			}
			if cancelled.Load() != (scenario == "cancel") || submitted.Load() != (scenario != "mismatch") {
				t.Fatal("unexpected requests")
			}
		})
	}
}

func TestConversation(t *testing.T) {
	h := []exchange{{"earlier", strings.Repeat("x", 16384)}, {"why", "because"}}
	p := prompt(h, "and now?")
	if strings.Contains(p, "earlier") || !strings.Contains(p, "because") || !strings.HasSuffix(p, "and now?") {
		t.Fatal("incorrect history")
	}
	if strings.ContainsAny(safe("\x1b[2J\u202e"), "\x1b\u202e") {
		t.Fatal("unsafe terminal output")
	}
	rows := []api.Status{{Owner: "bob", State: "Sharing", Provider: "fake"}, {Owner: "carol", State: "Sharing", Provider: "codex"}}
	w, _ := fixture(t)
	m := newModel(t.Context(), api.Client{}, w, rows)
	m.index = 0
	press := func(k rune) { m.Update(tea.KeyPressMsg{Code: k}) }
	press(tea.KeyEnter)
	press(tea.KeyEnter)
	if m.page != "chat" || m.worker != "bob" || len(m.paths) != 1 {
		t.Fatal(m.page, m.worker, m.paths)
	}
	m.history = h
	cmd := m.command("/patch change the file")
	m.Update(cmd())
	if m.confirm != "send" || m.mode != "patch" || m.cancel != nil {
		t.Fatal("missing confirmation")
	}
	for _, size := range [][2]int{{42, 16}, {80, 24}, {150, 40}} {
		m.resize(size[0], size[1])
		screen := m.View().Content
		if lipgloss.Width(screen) > size[0] || lipgloss.Height(screen) != size[1] {
			t.Fatalf("unexpected screen %dx%d at %v", lipgloss.Width(screen), lipgloss.Height(screen), size)
		}
	}
	press('n')
	m.command("/switch")
	press(tea.KeyDown)
	press(tea.KeyEnter)
	if m.worker != "carol" || len(m.history) != 0 {
		t.Fatal("context survived switch")
	}
}

func TestWorkerPickerInactiveProvider(t *testing.T) {
	m := &model{page: "workers", rows: []api.Status{{Owner: "alice", State: "Offline", Provider: "fake", Reason: "no session"}}}
	for _, width := range []int{55, 95} {
		if got := m.picker(width, 7); strings.Contains(got, "fake") || !strings.Contains(got, "no session") {
			t.Fatal(got)
		}
	}
	info, _, _ := m.footer()
	if !strings.Contains(info, "offline") {
		t.Fatal(info)
	}
	m.rows[0].State = "Sharing"
	m.rows[0].Reason = "ready"
	if got := m.picker(95, 7); !strings.Contains(got, "fake") {
		t.Fatal(got)
	}
}

func TestDraftReplacedByFinalAnswer(t *testing.T) {
	w, _ := fixture(t)
	m := newModel(t.Context(), api.Client{}, w, nil)
	m.page = "chat"
	m.provider = "claude"
	m.cancel = func() {}
	m.add("You", "hello")
	m.Update(progress{ID: "job", State: "writing response", Draft: "unverified text"})
	if !strings.Contains(m.view.View(), "unverified text") || len(m.history) != 0 {
		t.Fatal(m.view.View())
	}
	m.Update(outcome{result: api.Result{Summary: "verified answer"}})
	if strings.Contains(m.view.View(), "unverified text") || !strings.Contains(m.view.View(), "verified answer") || len(m.history) != 1 {
		t.Fatal(m.view.View())
	}
}

func TestOutputScrolling(t *testing.T) {
	w, _ := fixture(t)
	m := newModel(t.Context(), api.Client{}, w, nil)
	m.page = "chat"
	m.provider = "claude"
	m.add("You", "hello")
	m.cancel = func() {}
	lines := strings.Repeat("sample line\n", 60)
	m.Update(progress{Draft: lines})
	if m.View().MouseMode != tea.MouseModeCellMotion || !m.view.AtBottom() {
		t.Fatal("mouse capture or following disabled")
	}
	press := func(code rune) { m.Update(tea.KeyPressMsg{Code: code}) }
	bottom := m.view.YOffset()
	press(tea.KeyUp)
	if m.view.YOffset() != bottom-1 {
		t.Fatal("up")
	}
	press(tea.KeyDown)
	if !m.view.AtBottom() {
		t.Fatal("down")
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.view.AtBottom() {
		t.Fatal("wheel up")
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if !m.view.AtBottom() {
		t.Fatal("wheel down")
	}
	press(tea.KeyPgUp)
	offset := m.view.YOffset()
	if offset <= 0 || offset >= bottom {
		t.Fatal("page up")
	}
	m.Update(progress{Draft: lines + "more lines\nmore lines"})
	m.Update(partial{index: 1, total: 2, out: outcome{result: api.Result{Summary: lines}}})
	m.Update(outcome{result: api.Result{Summary: lines}})
	if m.view.YOffset() != offset {
		t.Fatalf("reading position changed from %d to %d", offset, m.view.YOffset())
	}
	press(tea.KeyHome)
	if !m.view.AtTop() {
		t.Fatal("home")
	}
	press(tea.KeyPgDown)
	if m.view.AtTop() {
		t.Fatal("page down")
	}
	press(tea.KeyEnd)
	if !m.view.AtBottom() {
		t.Fatal("end")
	}
	m.input.Focus()
	m.input.SetValue("keep this")
	press(tea.KeyHome)
	if !m.view.AtBottom() || m.input.Position() != 0 {
		t.Fatal("home while typing")
	}
}
