// Package pool holds the local broker's in-memory state. All transitions run
// under one lock. The clock is injected so timers can be tested without sleeps.
package pool

import (
	"devpool/internal/api"

	"slices"
	"sync"
	"time"
)

type worker struct {
	allowance         *api.Allowance
	reserve           *int
	profile           string
	jobs              int
	owner, sid, day   string
	until, seen, idle time.Time
	draining          bool
	daily, used       int
	active            *job
}

type job struct {
	api.Job
	draft                            string
	requester, key, hash, lease, sid string
	input                            api.Input
	result                           api.Result
	events                           []api.Event
	expires, start, deadline         time.Time
}

type Pool struct {
	owners  []string
	mu      sync.Mutex
	Now     func() time.Time
	workers map[string]*worker
	jobs    []*job
}

func New(clock func() time.Time, owners ...string) *Pool {
	if len(owners) == 0 {
		owners = api.DefaultOwners
	}
	p := &Pool{owners: slices.Clone(owners), Now: clock, workers: map[string]*worker{}}
	for _, name := range p.owners {
		p.workers[name] = &worker{owner: name, profile: "fake"}
	}
	return p
}

func (j *job) event(now time.Time, kind string) {
	j.Updated = now
	j.Version++
	j.events = append(j.events, api.Event{Seq: len(j.events) + 1, At: now, Kind: kind})
}

func (j *job) state(now time.Time, state string) { j.State = state; j.event(now, state) }

func (w *worker) remaining() int {
	held := 0
	if w.active != nil {
		held = w.active.input.Task.Timeout
	}
	return max(0, w.daily-w.used-held)
}

func (w *worker) status(n time.Time) api.Status {
	s := api.Status{Owner: w.owner, Provider: w.profile, State: "Offline", Reason: "no session"}
	if !w.seen.IsZero() {
		seen := w.seen
		s.Seen = &seen
	}
	if w.sid == "" {
		s.Provider = ""
		return s
	}
	if n.Sub(w.seen) >= 45*time.Second {
		s.Reason = "heartbeat timeout"
		return s
	}
	if w.profile != "fake" {
		s.Allowance = w.allowance.Fresh(n)
		s.Reserve = w.reserve
		left := w.jobs
		s.Jobs = &left
	}
	pct := 100 * w.remaining() / w.daily
	s.Capacity = &pct
	s.State = "Not available"
	switch {
	case w.draining:
		s.Reason = "draining"
	case !n.Before(w.until):
		s.Reason = "paused"
	case w.active != nil:
		s.Reason = "busy"
	case w.profile != "fake" && w.jobs <= 0:
		s.Reason = "job limit reached"
	case s.Allowance.Block(w.reserve) != "":
		s.Reason = s.Allowance.Block(w.reserve)
	case w.remaining() == 0:
		s.Reason = "budget exhausted"
	default:
		s.State = "Sharing"
		s.Reason = "ready"
		s.Free = 1
	}
	return s
}

func (p *Pool) finish(j *job, n time.Time, state string) {
	if w := p.workers[j.Worker]; w != nil && w.active == j {
		if j.State == "running" {
			charge := min(j.input.Task.Timeout, int((n.Sub(j.start)+time.Second-1)/time.Second))
			if state == "lost" || state == "expired" {
				charge = j.input.Task.Timeout
			}
			w.used += max(0, charge)
		}
		w.active = nil
		w.idle = n
	}
	j.draft = ""
	j.state(n, state)
	if state == "queued" {
		j.Worker = ""
	} else {
		j.input = api.Input{}
	}
}

func (p *Pool) tick(n time.Time) {
	for _, j := range p.jobs {
		switch j.State {
		case "queued", "offered":
			if !n.Before(j.Created.Add(15 * time.Minute)) {
				p.finish(j, n, "expired")
			} else if j.State == "offered" && !n.Before(j.expires) {
				p.release(j, n)
			}
		case "running":
			if !n.Before(j.expires) && j.expires.Before(j.deadline) {
				p.finish(j, n, "lost")
			} else if !n.Before(j.deadline) {
				p.finish(j, n, "expired")
			}
		default:
			if n.Sub(j.Updated) >= 24*time.Hour {
				j.result = api.Result{}
				j.Digest = ""
			}
		}
	}
	p.jobs = slices.DeleteFunc(p.jobs, func(j *job) bool { return n.Sub(j.Updated) >= 90*24*time.Hour })
	for _, w := range p.workers {
		if day := n.Format(time.DateOnly); day != w.day {
			w.day = day
			w.used = 0
		}
	}
}

func (p *Pool) release(j *job, n time.Time) {
	if j.Attempt >= 3 {
		p.finish(j, n, "expired")
	} else {
		p.finish(j, n, "queued")
	}
}

func (p *Pool) stop(w *worker, n time.Time, drain bool) {
	w.draining = drain
	w.until = n
	if j := w.active; j != nil {
		if j.State == "offered" && drain {
			p.release(j, n)
		} else if !drain {
			p.finish(j, n, "cancelled")
		}
	}
}

func (p *Pool) schedule(n time.Time) {
	counts := map[string]int{}
	for _, j := range p.jobs {
		if j.State == "offered" || j.State == "running" {
			counts[j.requester]++
		}
	}
	for _, j := range p.jobs {
		if j.State != "queued" || counts[j.requester] >= 2 {
			continue
		}
		t := j.input.Task
		var best *worker
		for _, name := range p.owners {
			w := p.workers[name]
			if t.Provider != "" && t.Provider != w.profile || t.Worker != "" && t.Worker != name || !w.fits(n, t.Timeout) {
				continue
			}
			if best == nil || w.idle.Before(best.idle) || w.idle.Equal(best.idle) && name < best.owner {
				best = w
			}
		}
		if best == nil {
			continue
		}
		j.Worker = best.owner
		j.sid = best.sid
		j.Attempt++
		j.expires = n.Add(15 * time.Second)
		j.state(n, "offered")
		best.active = j
		counts[j.requester]++
	}
}

func (w *worker) fits(n time.Time, seconds int) bool {
	return w.status(n).Free == 1 && seconds <= w.remaining() && w.window(n, seconds)
}

func (w *worker) window(n time.Time, seconds int) bool {
	end := n.Add(time.Duration(seconds) * time.Second)
	return !end.After(w.until) && !end.After(n.Truncate(24*time.Hour).Add(24*time.Hour))
}

func (p *Pool) find(id string) *job {
	for _, j := range p.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

func (p *Pool) previous(owner, key string, t api.Task, n time.Time) (*job, error) {
	for _, j := range p.jobs {
		if j.requester == owner && j.key == key && n.Sub(j.Created) < 24*time.Hour {
			return j, api.Check(api.Digest(t) == j.hash, 409, "key reused for different task")
		}
	}
	return nil, nil
}

func (p *Pool) submit(owner, key string, in api.Input, n time.Time) (api.Job, error) {
	if old, e := p.previous(owner, key, in.Task, n); old != nil {
		return old.Job, e
	}
	hash := api.Digest(in.Task)
	queued := 0
	for _, j := range p.jobs {
		if j.requester == owner && j.State == "queued" {
			queued++
		}
	}
	if queued >= 5 {
		return api.Job{}, api.Check(false, 429, "queue full")
	}
	j := &job{Job: api.Job{ID: "job_" + api.ID(), Created: n, Commit: in.Task.Commit}, requester: owner, key: key, hash: hash, input: in}
	j.state(n, "queued")
	p.jobs = append(p.jobs, j)
	return j.Job, nil
}

func (j *job) accept(w *worker, a int, n time.Time) (api.Lease, error) {
	if j.State != "offered" || w.active != j || j.sid != w.sid || a != j.Attempt || !w.window(n, j.input.Task.Timeout) || n.Sub(w.seen) >= 45*time.Second {
		return api.Lease{}, stale()
	}
	if w.profile != "fake" {
		if w.jobs <= 0 || w.allowance.Fresh(n).Block(w.reserve) != "" {
			return api.Lease{}, stale()
		}
		w.jobs--
	}
	token := api.ID()
	j.lease = api.Hash([]byte(token))
	j.start = n
	j.deadline = n.Add(time.Duration(j.input.Task.Timeout) * time.Second)
	j.expires = n.Add(45 * time.Second)
	j.state(n, "running")
	return api.Lease{Token: token, Deadline: j.deadline, Manifest: api.Digest(j.input)}, nil
}

func stale() error { return api.Check(false, 409, "stale session, offer or lease") }

func (p *Pool) publish(j *job, r api.Result, n time.Time) error {
	if j.State == "succeeded" {
		return api.Check(j.Digest == api.Digest(r), 409, "conflicting result")
	}
	if j.State != "running" {
		return stale()
	}
	j.result = r
	j.Digest = api.Digest(r)
	p.finish(j, n, "succeeded")
	return nil
}
