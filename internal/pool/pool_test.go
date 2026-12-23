package pool

import (
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"devpool/internal/runner"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fixture struct {
	s   *Server
	now time.Time
	w   *worker
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f.s = &Server{Pool: New(func() time.Time { return f.now }), Tokens: map[string]string{"alice": "request", "bob": "worker"}}
	f.s.tick(f.now)
	f.w = f.s.workers["bob"]
	f.w.sid = "session"
	f.w.seen = f.now
	f.w.until = f.now.Add(2 * time.Hour)
	f.w.daily = 7200
	return f
}

func (f *fixture) add(t *testing.T, worker string, seconds int) *job {
	t.Helper()
	j, e := f.s.submit("alice", api.ID(), api.Input{Task: api.Task{Worker: worker, Timeout: seconds}}, f.now)
	if e != nil {
		t.Fatal(e)
	}
	f.s.schedule(f.now)
	return f.s.find(j.ID)
}

func (f *fixture) advance(d time.Duration) { f.now = f.now.Add(d); f.s.tick(f.now) }

func (f *fixture) start(t *testing.T, seconds int) *job {
	t.Helper()
	j := f.add(t, "", seconds)
	if _, e := j.accept(f.w, 1, f.now); e != nil {
		t.Fatal(e)
	}
	return j
}

func TestBudgetAndPresence(t *testing.T) {
	f := setup(t)
	w := f.w
	w.used = 18 * 60
	if s := w.status(f.now); s.State != "Sharing" || *s.Capacity != 85 {
		t.Fatal(s)
	}
	blocked := f.add(t, "frank", 60)
	j := f.start(t, 600)
	if blocked.State != "queued" || w.remaining() != 5520 || w.status(f.now).State != "Not available" {
		t.Fatal("routing or reservation")
	}
	f.advance(4 * time.Second)
	f.s.stop(w, f.now, true)
	if j.State != "running" || w.status(f.now).Reason != "draining" {
		t.Fatal("drain")
	}
	f.s.finish(j, f.now, "succeeded")
	if w.used != 1084 || w.active != nil || w.status(f.now).Free != 0 {
		t.Fatal("settlement")
	}
	f.advance(41 * time.Second)
	if s := w.status(f.now); s.State != "Offline" || s.Capacity != nil {
		t.Fatal(s)
	}
}

func TestExpiry(t *testing.T) {
	f := setup(t)
	j := f.add(t, "", 10)
	for attempt := 1; attempt <= 3; attempt++ {
		if j.Attempt != attempt || j.State != "offered" {
			t.Fatal(j.Job)
		}
		f.advance(15 * time.Second)
		f.s.schedule(f.now)
	}
	if j.State != "expired" || f.w.used != 0 {
		t.Fatal(j.Job)
	}
	f = setup(t)
	j = f.add(t, "frank", 90)
	f.advance(15 * time.Minute)
	if j.State != "expired" {
		t.Fatal(j.Job)
	}
	f = setup(t)
	j = f.start(t, 20)
	f.advance(20 * time.Second)
	if j.State != "expired" || f.w.used != 20 {
		t.Fatal(j.Job)
	}
	f = setup(t)
	j = f.start(t, 90)
	f.advance(45 * time.Second)
	f.s.schedule(f.now)
	if j.State != "lost" || f.w.used != 90 || f.s.publish(j, api.Result{}, f.now) == nil {
		t.Fatal(j.Job)
	}
}

func TestCancelAndWindows(t *testing.T) {
	f := setup(t)
	j := f.start(t, 60)
	f.advance(time.Second)
	f.s.stop(f.w, f.now, false)
	if j.State != "cancelled" || f.w.used != 1 || f.w.active != nil || j.input.Task.Timeout != 0 {
		t.Fatal(j.Job)
	}
	f = setup(t)
	f.w.until = f.now.Add(20 * time.Second)
	if f.add(t, "", 21).State != "queued" {
		t.Fatal("share window")
	}
	f = setup(t)
	f.advance(12*time.Hour - time.Second)
	f.w.until = f.now.Add(time.Hour)
	f.w.seen = f.now
	if f.add(t, "", 2).State != "queued" {
		t.Fatal("UTC boundary")
	}
}

func TestConcurrentAPI(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	repo := t.TempDir()
	git := func(args ...string) string {
		out, e := artifact.Git(ctx, repo, args...)
		if e != nil {
			t.Fatal(args, e)
		}
		return out
	}
	git("init", "-b", "main")
	if e := os.WriteFile(filepath.Join(repo, "fixture"), []byte("TODO\n"), 0600); e != nil {
		t.Fatal(e)
	}
	git("add", "fixture")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "test")
	f.s.Repo = repo
	server := httptest.NewServer(f.s)
	defer server.Close()
	requester := api.Client{URL: server.URL, Token: "request", Key: "same"}
	worker := api.Client{URL: server.URL, Token: "worker", Session: "session", Attempt: 1}
	task := api.Task{Repo: "orders-api", Commit: git("rev-parse", "HEAD"), Paths: []string{"fixture"}, Mode: "patch", Provider: "fake", Prompt: "test", Timeout: 60}
	if ok, err := artifact.Preflight(ctx, requester, task.Commit); !ok || err != nil {
		t.Fatalf("approved revision: %v, %v", ok, err)
	}
	git("checkout", "-b", "side")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "side")
	for rev, reason := range map[string]string{
		"HEAD":                   "full Git commit ID",
		strings.Repeat("0", 40):  "missing",
		git("rev-parse", "HEAD"): "outside the approved main history",
	} {
		if ok, err := artifact.Preflight(ctx, requester, rev); ok || err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("unexpected preflight for %s: %v, %v", rev, ok, err)
		}
	}
	var wg sync.WaitGroup
	jobs := make([]api.Job, 20)
	for i := range jobs {
		wg.Go(func() {
			if e := requester.Call(ctx, "POST", "jobs", task, &jobs[i]); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	for _, j := range jobs {
		if j.ID == "" || j.ID != jobs[0].ID {
			t.Fatal(j)
		}
	}
	expect := func(e error, code int) {
		t.Helper()
		var failure *api.Error
		if !errors.As(e, &failure) || failure.Code != code {
			t.Fatalf("expected %d, got %v", code, e)
		}
	}
	task.Prompt = "changed"
	expect(requester.Call(ctx, "POST", "jobs", task, nil), 409)
	path := "jobs/" + jobs[0].ID + "/"
	var offer api.Offer
	if e := worker.Call(ctx, "GET", "offers", nil, &offer); e != nil || offer.ID != jobs[0].ID {
		t.Fatal(e, offer)
	}
	var leases [2]api.Lease
	for i := range leases {
		wg.Go(func() {
			if e := worker.Call(ctx, "POST", path+"accept", api.Claim{Attempt: 1}, &leases[i]); e != nil {
				var failure *api.Error
				if !errors.As(e, &failure) || failure.Code != 409 {
					t.Error(e)
				}
			}
		})
	}
	wg.Wait()
	if (leases[0].Token == "") == (leases[1].Token == "") {
		t.Fatal("expected exactly one lease")
	}
	expect(worker.Call(ctx, "GET", path+"input", nil, nil), 409)
	expect(worker.Call(ctx, "POST", path+"preview", "before lease", nil), 409)
	worker.Lease = leases[0].Token + leases[1].Token
	expect(worker.Call(ctx, "POST", path+"preview", "password=test", nil), 400)
	if err := worker.Call(ctx, "POST", path+"preview", "Draft text", nil); err != nil {
		t.Fatal(err)
	}
	var live api.Events
	expect(worker.Call(ctx, "GET", path+"events?preview=1", nil, &live), 404)
	if err := requester.Call(ctx, "GET", path+"events?preview=1", nil, &live); err != nil || live.Draft != "Draft text" {
		t.Fatal(err, live)
	}
	var logs api.Events
	if err := requester.Call(ctx, "GET", path+"events", nil, &logs); err != nil || logs.Draft != "" {
		t.Fatal(err, logs)
	}
	var input api.Input
	if e := worker.Call(ctx, "GET", path+"input", nil, &input); e != nil {
		t.Fatal(e)
	}
	result, e := runner.Fake(input, 1)
	if e != nil {
		t.Fatal(e)
	}
	bad := result
	bad.Diff += "../evil"
	expect(worker.Call(ctx, "PUT", path+"result", bad, nil), 400)
	bad = result
	bad.Base = "wrong"
	expect(worker.Call(ctx, "PUT", path+"result", bad, nil), 400)
	for range 2 {
		wg.Go(func() {
			if e := worker.Call(ctx, "PUT", path+"result", result, nil); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	expect(worker.Call(ctx, "GET", path+"result", nil, nil), 404)
	var page api.Events
	if e = requester.Call(ctx, "GET", path+"events?preview=1", nil, &page); e != nil || page.Draft != "" || page.State != "succeeded" || page.Cursor != 4 {
		t.Fatal(e, page)
	}
}

func TestProviderAndLocalBudget(t *testing.T) {
	f := setup(t)
	f.w.profile = "codex"
	f.w.jobs = 1
	send := func(provider string) *job {
		j, e := f.s.submit("alice", api.ID(), api.Input{Task: api.Task{Provider: provider, Timeout: 60}}, f.now)
		if e != nil {
			t.Fatal(e)
		}
		f.s.schedule(f.now)
		return f.s.find(j.ID)
	}
	other := send("claude")
	j := send("codex")
	if other.State != "queued" || j.State != "offered" || f.w.jobs != 1 {
		t.Fatal(other.State, j.State)
	}
	f.advance(15 * time.Second)
	f.s.schedule(f.now)
	if _, e := j.accept(f.w, 2, f.now); e != nil {
		t.Fatal(e)
	}
	f.s.finish(j, f.now, "cancelled")
	if send("codex").State != "queued" || f.w.status(f.now).Free != 0 || f.w.jobs != 0 {
		t.Fatal("limit not enforced")
	}
}

func TestAllowanceHeartbeat(t *testing.T) {
	f := setup(t)
	server := httptest.NewServer(f.s)
	defer server.Close()
	c := api.Client{URL: server.URL, Token: "worker"}
	reserve := 20
	var session api.Session
	ctx := context.Background()
	if e := c.Call(ctx, "POST", "sessions", api.Share{Profile: "claude", Jobs: 2, Daily: 7200, Until: f.now.Add(time.Hour), Reserve: &reserve}, &session); e != nil {
		t.Fatal(e)
	}
	c.Session = session.ID
	j, e := f.s.submit("alice", "a", api.Input{Task: api.Task{Provider: "claude", Timeout: 60}}, f.now)
	if e != nil {
		t.Fatal(e)
	}
	f.s.schedule(f.now)
	if f.s.find(j.ID).State != "queued" || f.w.status(f.now).Reason != "allowance unknown" {
		t.Fatal("unknown quota admitted")
	}
	beat := func(left float64) {
		a := api.Allowance{At: f.now, Five: &api.Window{Left: 75, Reset: f.now.Add(time.Hour)}, Week: &api.Window{Left: left, Reset: f.now.Add(time.Hour)}}
		if e := c.Call(ctx, "POST", "sessions/"+c.Session+"/beat", api.Beat{Allowance: &a}, nil); e != nil {
			t.Fatal(e)
		}
	}
	beat(21)
	f.s.schedule(f.now)
	if f.s.find(j.ID).State != "offered" {
		t.Fatal("eligible job blocked")
	}
	beat(20)
	if f.s.find(j.ID).State != "queued" || f.w.jobs != 2 || f.w.status(f.now).Reason != "provider reserve" {
		t.Fatal("offer not released")
	}
	beat(70)
	f.advance(10 * time.Minute)
	f.w.seen = f.now
	if f.w.status(f.now).Free != 0 {
		t.Fatal("stale reading admitted")
	}
}

func TestCustomRoster(t *testing.T) {
	s := &Server{Pool: New(time.Now, "laptop", "desktop"), Tokens: map[string]string{"desktop": "request", "laptop": "worker"}}
	ts := httptest.NewServer(s)
	defer ts.Close()
	ctx := context.Background()
	c := api.Client{URL: ts.URL, Token: "request"}
	var rows []api.Status
	if e := c.Call(ctx, "GET", "workers", nil, &rows); e != nil || len(rows) != 2 || rows[0].Owner != "laptop" || rows[1].Owner != "desktop" {
		t.Fatal(rows, e)
	}
	e := c.Call(ctx, "POST", "jobs", api.Task{Worker: "alice"}, nil)
	if e == nil || e.Error() != "worker is not enrolled in this pool" {
		t.Fatal(e)
	}
	for _, bad := range []string{"", "../abc", "Laptop", "a.config", "a/b", "a b"} {
		if api.ValidOwner(bad) {
			t.Fatal(bad)
		}
	}
}

func TestLocalProjects(t *testing.T) {
	t.Setenv("DEV_USER", "alice")
	t.Setenv("POOL_HOME", t.TempDir())
	f := setup(t)
	ctx := t.Context()
	makeProject := func(name string) (string, string) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "fixture"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		git := func(args ...string) string {
			out, err := artifact.Git(ctx, dir, args...)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		git("init", "-b", "main")
		git("add", "fixture")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", name)
		return git("rev-parse", "--show-toplevel"), git("rev-parse", "HEAD")
	}
	f.s.Repo, _ = makeProject("default")
	root, head := makeProject("second")
	ts := httptest.NewServer(f.s)
	defer ts.Close()
	c := api.Client{URL: ts.URL, Token: "request", Key: "project"}
	if ok, err := artifact.CheckProject(ctx, c, artifact.DefaultProject, head); ok || err == nil {
		t.Fatal("unexpected default access")
	}
	id, err := artifact.ApproveProject(ctx, c, root, head)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := artifact.CurrentProject(root); err != nil || got != id {
		t.Fatal(got, err)
	}
	task := api.Task{Repo: id, Commit: head, Paths: []string{"fixture"}, Mode: "review", Provider: "fake", Prompt: "test", Timeout: 60}
	other := api.Client{URL: ts.URL, Token: "worker", Key: "other"}
	if err = other.Call(ctx, "POST", "jobs", task, nil); err == nil || !strings.Contains(err.Error(), "not approved") {
		t.Fatal(err)
	}
	var job api.Job
	if err = c.Call(ctx, "POST", "jobs", task, &job); err != nil || job.ID == "" {
		t.Fatal(job, err)
	}
	if err = artifact.ForgetProject(root); err != nil {
		t.Fatal(err)
	}
	c.Key = "after"
	if err = c.Call(ctx, "POST", "jobs", task, nil); err == nil || !strings.Contains(err.Error(), "not approved") {
		t.Fatal(err)
	}
}
