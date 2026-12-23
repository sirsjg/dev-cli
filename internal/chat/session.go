// Package chat is a terminal client for the existing pool API. Each message
// becomes one independently billed job with bounded conversational context.
package chat

import (
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"devpool/internal/runner"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

type workspace struct {
	root, branch, head, prefix, project string
	files                               []string
	blobs                               map[string]blob
	excluded                            int
}

func openWorkspace(ctx context.Context, dir string) (workspace, error) {
	var w workspace
	root, e := artifact.Git(ctx, dir, "rev-parse", "--show-toplevel")
	if e != nil {
		return w, errors.New("open a Git checkout to use agents code")
	}
	w.root = root
	w.project, e = artifact.CurrentProject(root)
	if e != nil {
		return w, e
	}
	w.prefix, _ = artifact.Git(ctx, dir, "rev-parse", "--show-prefix")
	w.branch, _ = artifact.Git(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	w.head, e = artifact.Git(ctx, dir, "rev-parse", "HEAD")
	if e != nil || len(w.head) != 40 {
		return w, errors.New("a committed Git revision is required")
	}
	tree, e := artifact.Git(ctx, dir, "ls-tree", "-rlz", "--full-name", w.head, "--", ".")
	if e != nil {
		return w, e
	}
	w.blobs = map[string]blob{}
	for _, row := range strings.Split(tree, "\x00") {
		meta, path, ok := strings.Cut(row, "\t")
		if !ok || !strings.HasPrefix(path, w.prefix) {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 4 || !strings.HasPrefix(fields[0], "100") || fields[1] != "blob" || !artifact.ValidPath(path) {
			w.excluded++
			continue
		}
		size, err := strconv.Atoi(fields[3])
		if err != nil || size < 0 {
			return w, errors.New("invalid Git blob size")
		}
		w.blobs[path] = blob{oid: fields[2], size: size}
		w.files = append(w.files, path)
	}
	if len(w.files) == 0 {
		return w, errors.New("no supported tracked files under this directory")
	}
	return w, nil
}

func (w workspace) resolve(scopes []string) ([]string, error) {
	var paths []string
	for _, scope := range scopes {
		scope = strings.TrimSuffix(scope, "/")
		if scope == "." {
			paths = append(paths, w.files...)
			continue
		}
		scope = strings.TrimPrefix(scope, "./")
		if !artifact.ValidPath(scope) {
			return nil, fmt.Errorf("invalid path %q", scope)
		}
		full := w.prefix + scope
		found := false
		for _, p := range w.files {
			if p == full || strings.HasPrefix(p, full+"/") {
				found = true
				paths = append(paths, p)
			}
		}
		if !found {
			return nil, fmt.Errorf("no tracked files for %q", scope)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

func (w workspace) check(ctx context.Context, clean bool) error {
	head, e := artifact.Git(ctx, w.root, "rev-parse", "HEAD")
	if e != nil || head != w.head {
		return errors.New("HEAD changed. Reopen dev agents code for the new revision.")
	}
	if clean {
		dirty, e := artifact.Git(ctx, w.root, "status", "--porcelain", "--untracked-files=normal")
		if e != nil || dirty != "" {
			return errors.New("The checkout has local changes. Commit and publish them or restore a clean checkout before sending.")
		}
	}
	return nil
}

type exchange struct{ Question, Answer string }

func prompt(history []exchange, question string) string {
	// Include only complete, recent exchanges. Never truncate the new request.
	var prior string
	for i := len(history) - 1; i >= 0 && i >= len(history)-6; i-- {
		part := "User: " + history[i].Question + "\nAssistant: " + history[i].Answer + "\n"
		if len(part)+len(prior)+len(question)+100 > 16384 {
			break
		}
		prior = part + prior
	}
	if prior == "" {
		return question
	}
	return "Earlier conversation about this revision:\n" + prior + "\nCurrent request:\n" + question
}

type progress struct{ ID, State, Draft string }
type outcome struct {
	previous string
	job      api.Job
	result   api.Result
	err      error
}

func roster(ctx context.Context, c api.Client) ([]api.Status, error) {
	var rows []api.Status
	e := c.Call(ctx, "GET", "workers", nil, &rows)
	return rows, e
}

func available(rows []api.Status, owner, provider string) error {
	for _, r := range rows {
		if r.Owner != owner {
			continue
		}
		if r.State != "Sharing" {
			return fmt.Errorf("%s is unavailable (%s). Choose /workers to switch.", owner, r.Reason)
		}
		if r.Provider != provider {
			return fmt.Errorf("%s is sharing %s. Use /workers to confirm a new selection.", owner, r.Provider)
		}
		return nil
	}
	return fmt.Errorf("worker %q is not enrolled", owner)
}

func runTurn(ctx context.Context, c api.Client, w workspace, t api.Task, notify func(progress)) (out outcome) {
	if out.err = w.check(ctx, true); out.err != nil {
		return
	}
	if !artifact.Valid(t) {
		out.err = errors.New("Check the prompt and scope. The 16 KiB limit and secret scan apply to the whole conversation sent.")
		return
	}
	in, err := artifact.Snapshot(ctx, w.root, t)
	if err != nil {
		out.err = err
		return
	}
	rows, err := roster(ctx, c)
	if err != nil {
		out.err = err
		return
	}
	if out.err = available(rows, t.Worker, t.Provider); out.err != nil {
		return
	}
	c.Key = api.ID()
	if out.err = os.WriteFile(api.Path("last-key"), []byte(c.Key), 0600); out.err != nil {
		return
	}
	if out.err = ctx.Err(); out.err != nil {
		return
	}
	// Let submission return its ID even if Ctrl-C arrives during POST, so
	// cancellation can fence the right job. The HTTP client bounds the wait.
	if out.err = c.Call(context.WithoutCancel(ctx), "POST", "jobs", t, &out.job); out.err != nil {
		return
	}
	path := "jobs/" + out.job.ID
	terminal := false
	defer func() {
		if !terminal && out.err != nil {
			stop, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			if e := c.Call(stop, "POST", path+"/cancel", nil, nil); e != nil {
				out.err = fmt.Errorf("Cancellation unconfirmed. Check dev agents logs %s", out.job.ID)
			} else if ctx.Err() != nil {
				out.err = errors.New("Stopped waiting. Cancellation requested.")
			}
		}
	}()
	cursor := 0
	lastDraft := ""
	for {
		var page api.Events
		if out.err = c.Call(ctx, "GET", path+"/events?after="+strconv.Itoa(cursor)+"&preview=1", nil, &page); out.err != nil {
			return
		}
		for _, event := range page.Events {
			notify(progress{ID: out.job.ID, State: event.Kind})
		}
		if page.State == "running" && page.Draft != lastDraft && runner.ValidDraft(page.Draft) {
			lastDraft = page.Draft
			notify(progress{ID: out.job.ID, State: "writing response", Draft: lastDraft})
		}
		cursor = page.Cursor
		switch page.State {
		case "queued", "offered", "running":
			select {
			case <-ctx.Done():
				out.err = ctx.Err()
				return
			case <-time.After(350 * time.Millisecond):
			}
			continue
		case "succeeded":
			terminal = true
		default:
			terminal = true
			out.err = fmt.Errorf("Job %s. Check the worker or try a smaller scope.", page.State)
			return
		}
		break
	}
	if out.err = c.Call(ctx, "GET", path, nil, &out.job); out.err != nil {
		return
	}
	if out.err = c.Call(ctx, "GET", path+"/result", nil, &out.result); out.err != nil {
		return
	}
	expected, e := runner.Rebuild(in, out.job.Attempt, out.result)
	if e != nil || out.job.Worker != t.Worker || out.job.Commit != w.head || out.job.Digest != api.Digest(out.result) || !reflect.DeepEqual(expected, out.result) {
		out.err = errors.New("Result did not match the selected files, worker or revision.")
	}
	return
}

// Keep one verified proposal per path, all relative to the pinned HEAD.
type change []fileChange

type fileChange struct {
	diff, path, before, after string
}

func proposed(r api.Result) (change, error) {
	path, _, ok := strings.Cut(strings.TrimPrefix(r.Diff, "diff --git a/"), " b/")
	if !ok || !artifact.ValidPath(path) || r.Digests[path] == "" {
		return change{}, errors.New("Invalid patch target.")
	}
	return change{{diff: r.Diff, path: path, before: r.Digests[path]}}, nil
}

func (c change) merge(next change) (change, error) {
	combined := slices.Clone(c)
	for _, item := range next {
		i := slices.IndexFunc(combined, func(f fileChange) bool { return f.path == item.path })
		if i >= 0 {
			combined[i] = item
		} else {
			combined = append(combined, item)
		}
	}
	if len(combined) > 50 || len(combined.diff()) > 1<<20 {
		return c, errors.New("Combined patch exceeds 50 files or 1 MiB. Kept the previous proposal.")
	}
	return combined, nil
}

func (c change) label() string {
	if len(c) == 1 {
		return c[0].path
	}
	return fmt.Sprintf("%d files", len(c))
}

func (c change) diff() string {
	var text strings.Builder
	for _, file := range c {
		text.WriteString(file.diff)
	}
	return text.String()
}

func (w workspace) fileHash(path string) (string, error) {
	file := filepath.Join(w.root, path)
	info, e := os.Lstat(file)
	if e != nil || !info.Mode().IsRegular() {
		return "", errors.New("Expected a tracked regular file.")
	}
	real, e := filepath.EvalSymlinks(file)
	if e != nil || real != file {
		return "", errors.New("Refusing a linked path.")
	}
	data, e := os.ReadFile(file)
	return api.Hash(data), e
}

// Only verified results from runTurn can reach this method. Git never
// stages the edit, and reverse application requires exact post-edit bytes.
func (w workspace) edit(ctx context.Context, c change, undo bool) (change, error) {
	if e := w.check(ctx, !undo); e != nil {
		return c, e
	}
	diff := c.diff()
	args := []string{"-c", "core.hooksPath=/dev/null", "apply", "--whitespace=nowarn"}
	if undo {
		args = append(args, "--reverse")
	}
	for _, check := range []bool{true, false} {
		for _, file := range c {
			want := file.before
			if undo {
				want = file.after
				if _, e := artifact.Git(ctx, w.root, "diff", "--cached", "--quiet", "HEAD", "--", file.path); e != nil {
					return c, fmt.Errorf("Cannot undo staged changes in %s.", file.path)
				}
			}
			got, e := w.fileHash(file.path)
			if e != nil || got != want {
				return c, fmt.Errorf("%s changed. Refusing to overwrite local edits.", file.path)
			}
		}
		flags := slices.Clone(args)
		if check {
			flags = append(flags, "--check")
		}
		cmd := exec.CommandContext(ctx, "git", append(flags, "-")...)
		cmd.Dir = w.root
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		cmd.Stdin = strings.NewReader(diff)
		if cmd.Run() != nil {
			return c, errors.New("Git could not apply the patch cleanly. Check git status.")
		}
	}
	if !undo {
		c = slices.Clone(c)
		for i, file := range c {
			hash, e := w.fileHash(file.path)
			if e != nil {
				return c, errors.New("Edit applied but unable to confirm file contents. Check git diff.")
			}
			c[i].after = hash
		}
	}
	return c, nil
}
