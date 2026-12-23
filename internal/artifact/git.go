package artifact

import (
	"bytes"
	"context"
	"devpool/internal/api"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

func Git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_LAZY_FETCH=1"}
	b, e := cmd.Output()
	return strings.TrimSpace(string(b)), e
}

var sha = regexp.MustCompile("^[0-9a-f]{40}$")
var safe = regexp.MustCompile("^[a-zA-Z0-9_./-]+$")
var secret = regexp.MustCompile(`(?i)(BEGIN [A-Z ]*PRIVATE KEY|gh[pousr]_[a-z0-9]{20}|sk-[a-z0-9_-]{16}|AKIA[A-Z0-9]{16}|(password|api[_-]?key|secret|token)\s*[:=]\s*\S+|[\w.+-]+@[\w.-]+\.[a-z]{2,})`)

func Sensitive(s string) bool { return secret.MatchString(s) }

func ValidPath(p string) bool {
	if !safe.MatchString(p) || !filepath.IsLocal(p) || filepath.Clean(p) != p || p == "." || strings.HasPrefix(p, "-") {
		return false
	}
	for _, s := range strings.Split(strings.ToLower(p), "/") {
		if s == ".." || s == ".git" || strings.HasPrefix(s, ".env") || strings.Contains(s, "credential") || s == "id_rsa" || strings.HasSuffix(s, ".pem") || strings.HasSuffix(s, ".key") {
			return false
		}
	}
	return true
}

func Valid(t api.Task) bool {
	if (t.Repo != DefaultProject && !projectID.MatchString(t.Repo)) || !sha.MatchString(t.Commit) || !api.Provider(t.Provider) || t.Mode != "review" && t.Mode != "patch" || t.Timeout < 1 || t.Timeout > 600 || t.Worker != "" && !api.ValidOwner(t.Worker) || len(t.Paths) == 0 || len(t.Prompt) > 16384 || strings.TrimSpace(t.Prompt) == "" || secret.MatchString(t.Prompt) {
		return false
	}
	seen := map[string]bool{}
	for _, p := range t.Paths {
		key := strings.ToLower(p)
		if !ValidPath(p) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// CheckRevision checks membership in the configured mirror without reading
// source files. Never accept a revision expression or a repository from HTTP.
func CheckRevision(ctx context.Context, repo, commit string) error {
	if !sha.MatchString(commit) {
		return fmt.Errorf("expected a full Git commit ID")
	}
	tip, e := Git(ctx, repo, "rev-parse", "--verify", "refs/heads/main^{commit}")
	if e != nil {
		return fmt.Errorf("cannot read main in the broker's approved repository")
	}
	if commit == tip {
		return nil
	}
	if kind, err := Git(ctx, repo, "cat-file", "-t", commit); err != nil || kind != "commit" {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("commit %.12s is missing from the broker's approved repository (main %.12s). Check that this is the approved project and its mirror is up to date", commit, tip)
	}
	_, e = Git(ctx, repo, "merge-base", "--is-ancestor", commit, tip)
	if e == nil {
		return nil
	}
	var exit *exec.ExitError
	if errors.As(e, &exit) && exit.ExitCode() == 1 {
		return fmt.Errorf("commit %.12s is present but is outside the approved main history (%.12s)", commit, tip)
	}
	return fmt.Errorf("could not check the approved Git history for %.12s", commit)
}

func Bundle(ctx context.Context, repo string, t api.Task) (api.Input, error) {
	if !Valid(t) {
		return api.Input{}, fmt.Errorf("invalid task, paths or sensitive prompt")
	}
	if e := CheckRevision(ctx, repo, t.Commit); e != nil {
		return api.Input{}, e
	}
	return Snapshot(ctx, repo, t)
}

// Snapshot reads tracked blobs at an immutable revision. The broker must use
// Bundle to check reachability before calling this on behalf of a requester.
func Snapshot(ctx context.Context, repo string, t api.Task) (api.Input, error) {
	in := api.Input{Task: t}
	bad := fmt.Errorf("invalid task, paths or sensitive prompt")
	if !Valid(t) {
		return in, bad
	}
	tree, e := Git(ctx, repo, "ls-tree", "-rlz", t.Commit)
	if e != nil {
		return in, fmt.Errorf("could not list files at %.12s", t.Commit)
	}
	seen := map[string]bool{}
	matched := map[string]bool{}
	total := 0
	for _, row := range strings.Split(tree, "\x00") {
		meta, p, ok := strings.Cut(row, "\t")
		if !ok {
			continue
		}
		selected := false
		for _, scope := range t.Paths {
			if p == scope || strings.HasPrefix(p, scope+"/") {
				selected = true
				matched[scope] = true
			}
		}
		if !selected {
			continue
		}
		var mode, kind, oid string
		var size int
		_, e := fmt.Sscan(meta, &mode, &kind, &oid, &size)
		key := strings.ToLower(p)
		total += size
		switch {
		case !ValidPath(p):
			return in, fmt.Errorf("scope contains a restricted path. Select a narrower folder")
		case seen[key]:
			return in, fmt.Errorf("case-colliding Git paths at %s", p)
		case e != nil || kind != "blob" || mode != "100644" && mode != "100755":
			return in, fmt.Errorf("%s is not a tracked regular file", p)
		case total > 20<<20 || len(seen) >= 2000:
			return in, fmt.Errorf("selection exceeds 20 MiB or 2,000 files")
		case t.Provider != "fake" && total > 64<<10:
			return in, fmt.Errorf("selection exceeds 64 KiB of live input. Choose fewer files")
		}
		seen[key] = true
		cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "cat-file", "blob", oid)
		cmd.Dir = repo
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_LAZY_FETCH=1"}
		b, e := cmd.Output()
		if e != nil || len(b) != size {
			return in, fmt.Errorf("could not read Git blob for %s", p)
		}
		if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return in, fmt.Errorf("%s contains binary or non-UTF-8 data", p)
		}
		if secret.Match(b) {
			return in, fmt.Errorf("possible secret or email detected in %s. Exclude it from the selection", p)
		}
		in.Files = append(in.Files, api.File{Path: p, Data: string(b), SHA: api.Hash(b)})
	}
	for _, path := range t.Paths {
		if !matched[path] {
			return in, fmt.Errorf("path %s is missing at %.12s", path, t.Commit)
		}
	}
	return in, nil
}

// CheckPatch uses a private directory containing only the tracked text files.
// No repository, hooks or worker-supplied commands are installed here.
func CheckPatch(ctx context.Context, files []api.File, diff string) error {
	dir, e := os.MkdirTemp("", "pool-check-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	for _, f := range files {
		if !ValidPath(f.Path) {
			return fmt.Errorf("bad path")
		}
		path := filepath.Join(dir, f.Path)
		if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			return e
		}
		if e = os.WriteFile(path, []byte(f.Data), 0600); e != nil {
			return e
		}
	}
	cmd := exec.CommandContext(ctx, "git", "apply", "--check", "--no-index", "-")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(diff)
	cmd.Env = []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	return cmd.Run()
}
