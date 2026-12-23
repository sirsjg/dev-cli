package chat

import (
	"devpool/internal/api"
	"devpool/internal/artifact"
	"devpool/internal/runner"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func folderFixture(t *testing.T) workspace {
	t.Helper()
	w, _ := fixture(t)
	sub := filepath.Join(w.root, "pkg")
	if err := os.Mkdir(filepath.Join(sub, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		"nested/second.txt": "TODO two\n",
		"nested/binary":     "\x00",
		"nested/secret.txt": "password=example\n",
		"large.txt":         strings.Repeat("a", 65537),
		"nested/b.txt":      strings.Repeat("b", 40000),
		"c.txt":             strings.Repeat("c", 40000),
		".env":              "hidden",
	} {
		if e := os.WriteFile(filepath.Join(sub, path), []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, args := range [][]string{{"add", "."}, {"-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-m", "folder"}} {
		if _, e := artifact.Git(t.Context(), w.root, args...); e != nil {
			t.Fatal(e)
		}
	}
	w, e := openWorkspace(t.Context(), sub)
	if e != nil {
		t.Fatal(e)
	}
	return w
}

func TestFolderSelection(t *testing.T) {
	w := folderFixture(t)
	all, e := w.resolve([]string{".", "nested/"})
	if e != nil || len(all) != 7 || w.excluded != 1 || !slices.Equal(all, w.files) {
		t.Fatal(all, w.excluded, e)
	}
	paths, e := w.resolve([]string{"./nested/", "nested/second.txt"})
	if e != nil || len(paths) != 4 {
		t.Fatal(paths, e)
	}
	for _, bad := range []string{"..", "/", "../other", "nested/../nested", "./.env"} {
		if _, e := w.resolve([]string{bad}); e == nil {
			t.Fatal("accepted", bad)
		}
	}
	m := newModel(t.Context(), api.Client{}, w, []api.Status{{Owner: "bob", State: "Sharing", Provider: "fake"}})
	m.pickWorker()
	if len(m.choices) != 9 || m.choices[1].label != "nested/" {
		t.Fatal(m.choices)
	}
	press := func(k rune) { m.Update(tea.KeyPressMsg{Code: k}) }
	press(tea.KeySpace)
	press(tea.KeyDown)
	press(tea.KeySpace)
	press(tea.KeyEnter)
	if len(m.paths) != 3 || slices.Contains(m.paths, "pkg/nested/second.txt") {
		t.Fatal(m.paths)
	}
	m.command("/folder .")
	if !slices.Equal(m.paths, all) {
		t.Fatal(m.paths)
	}
	m.command("/folder nested")
	if !slices.Equal(m.paths, paths) {
		t.Fatal(m.paths)
	}
}

func TestReviewPlan(t *testing.T) {
	w := folderFixture(t)
	plan := w.prepare(t.Context(), w.files, "claude", "review")
	if plan.err != nil || len(plan.batches) != 2 || plan.count != 4 || len(plan.excluded) != 3 {
		t.Fatal(plan)
	}
	var sent []string
	for _, part := range plan.batches {
		bytes := 0
		for _, p := range part {
			bytes += w.blobs[p].size
		}
		if bytes > 64<<10 {
			t.Fatal("overflow")
		}
		sent = append(sent, part...)
	}
	if !slices.Equal(sent, []string{"pkg/c.txt", "pkg/file.txt", "pkg/nested/b.txt", "pkg/nested/second.txt"}) {
		t.Fatal(sent)
	}
	if w.prepare(t.Context(), w.files, "claude", "patch").err == nil {
		t.Fatal("oversized patch accepted")
	}
}

func TestCombinedEdits(t *testing.T) {
	w := folderFixture(t)
	ctx := t.Context()
	var changes change
	for _, p := range []string{"pkg/file.txt", "pkg/nested/second.txt", "pkg/file.txt"} {
		task := api.Task{Repo: "orders-api", Provider: "fake", Mode: "patch", Commit: w.head, Paths: []string{p}, Prompt: "finish", Timeout: 30}
		in, e := artifact.Snapshot(ctx, w.root, task)
		if e != nil {
			t.Fatal(e)
		}
		result, e := runner.Fake(in, 1)
		if e != nil {
			t.Fatal(e)
		}
		proposal, e := proposed(result)
		if e != nil {
			t.Fatal(e)
		}
		changes, e = changes.merge(proposal)
		if e != nil {
			t.Fatal(e)
		}
	}
	if len(changes) != 2 {
		t.Fatal(changes)
	}
	applied, e := w.edit(ctx, changes, false)
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range applied {
		b, e := os.ReadFile(filepath.Join(w.root, f.path))
		if e != nil || !strings.Contains(string(b), "DONE") {
			t.Fatal(string(b), e)
		}
	}
	if _, e = w.edit(ctx, applied, true); e != nil {
		t.Fatal(e)
	}
	if e = w.check(ctx, true); e != nil {
		t.Fatal(e)
	}
	applied, e = w.edit(ctx, changes, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(w.root, applied[1].path), []byte("new work"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = w.edit(ctx, applied, true); e == nil {
		t.Fatal("unsafe undo")
	}
	if h, _ := w.fileHash(applied[0].path); h != applied[0].after {
		t.Fatal("partial undo")
	}
}
