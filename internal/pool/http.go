package pool

import (
	"bytes"
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"devpool/internal/runner"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
)

type Server struct {
	*Pool
	Repo              string
	Bootstrap, Tokens map[string]string
}

func (s *Server) Sweep(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.mu.Lock()
			s.tick(s.Now().UTC())
			s.mu.Unlock()
		}
	}
}

func decode(b []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return api.Check(d.Decode(out) == nil && d.Decode(new(any)) == io.EOF, 400, "invalid JSON")
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	result, err := s.handle(w, r)
	if err != nil {
		var e *api.Error
		if !errors.As(err, &e) {
			e = &api.Error{Code: 400, Message: err.Error(), ID: api.ID()}
		}
		if e.Retry {
			w.Header().Set("Retry-After", "5")
		}
		w.WriteHeader(e.Code)
		result = e
	} else if result == nil {
		w.WriteHeader(204)
		return
	} else if r.Method == "POST" && r.URL.Path == "/v1/jobs" {
		w.WriteHeader(202)
	}
	json.NewEncoder(w).Encode(result)
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) (any, error) {
	missing := api.Check(false, 404, "not found")
	path, ok := strings.CutPrefix(r.URL.Path, "/v1/")
	if !ok {
		return nil, missing
	}
	route := r.Method + " " + path
	limit := int64(64 << 10)
	if r.Method == "PUT" {
		limit = 8 << 20
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return nil, api.Check(false, 413, "body too large")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	auth := r.Header.Get("Authorization")
	if route == "POST login" {
		for name, key := range s.Bootstrap {
			if auth == "Bearer "+key {
				if s.Tokens[name] == "" {
					s.Tokens[name] = api.ID()
				}
				return s.Tokens[name], nil
			}
		}
	}
	owner := ""
	for name, key := range s.Tokens {
		if auth == "Bearer "+key {
			owner = name
		}
	}
	if owner == "" {
		return nil, api.Check(false, 401, "run dev agents login")
	}
	n := s.Now().UTC()
	s.tick(n)
	worker := s.workers[owner]
	sid := r.Header.Get("X-Session")
	switch route {
	case "POST logout":
		s.stop(worker, n, false)
		worker.sid = ""
		delete(s.Tokens, owner)
		return nil, nil
	case "GET workers":
		var roster []api.Status
		for _, name := range s.owners {
			roster = append(roster, s.workers[name].status(n))
		}
		return roster, nil
	case "POST revisions/check":
		var revision api.Revision
		if e := decode(b, &revision); e != nil {
			return nil, e
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		s.mu.Unlock()
		if revision.Repo == "" {
			revision.Repo = artifact.DefaultProject
		}
		root, e := artifact.ProjectRoot(ctx, owner, revision.Repo, s.Repo)
		if e == nil {
			e = artifact.CheckRevision(ctx, root, revision.Commit)
			if e != nil && revision.Repo == artifact.DefaultProject {
				e = api.Check(false, 409, e.Error()+". For a different checkout on the broker host, run dev agents code there to review local approval")
			}
		}
		s.mu.Lock()
		if "Bearer "+s.Tokens[owner] != auth {
			return nil, api.Check(false, 401, "session ended")
		}
		return nil, e
	case "POST jobs":
		var t api.Task
		if e := decode(b, &t); e != nil {
			return nil, e
		}
		if t.Worker != "" && s.workers[t.Worker] == nil {
			return nil, api.Check(false, 400, "worker is not enrolled in this pool")
		}
		key := r.Header.Get("Idempotency-Key")
		if len(key) == 0 || len(key) > 128 || !artifact.Valid(t) {
			return nil, api.Check(false, 400, "invalid job, key, or sensitive prompt")
		}
		if old, e := s.previous(owner, key, t, n); old != nil {
			return old.Job, e
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		s.mu.Unlock()
		root, e := artifact.ProjectRoot(ctx, owner, t.Repo, s.Repo)
		var in api.Input
		if e == nil {
			in, e = artifact.Bundle(ctx, root, t)
		}
		s.mu.Lock()
		if e != nil {
			return nil, e
		}
		if "Bearer "+s.Tokens[owner] != auth {
			return nil, api.Check(false, 401, "session ended")
		}
		n = s.Now().UTC()
		s.tick(n)
		return s.submit(owner, key, in, n)
	case "POST sessions":
		var a api.Share
		if e := decode(b, &a); e != nil {
			return nil, e
		}
		if a.Reserve != nil && (*a.Reserve < 0 || *a.Reserve > 99 || a.Profile == "fake") || !api.Provider(a.Profile) || a.Profile != "fake" && (a.Jobs < 1 || a.Jobs > 100) || a.Daily <= 0 || a.Daily > 86400 || !a.Until.After(n) {
			return nil, api.Check(false, 400, "invalid share settings")
		}
		if worker.active != nil {
			return nil, stale()
		}
		worker.sid = api.ID()
		worker.daily = a.Daily
		worker.jobs = a.Jobs
		worker.profile = a.Profile
		worker.reserve = a.Reserve
		worker.allowance = a.Allowance.Fresh(n)
		worker.until = a.Until
		worker.idle = n
		worker.seen = n
		worker.draining = false
		return api.Session{ID: worker.sid, Heartbeat: 15}, nil
	case "POST sessions/current/stop":
		var a api.Stop
		if e := decode(b, &a); e != nil {
			return nil, e
		}
		if sid != "" && sid != worker.sid {
			return nil, stale()
		}
		s.stop(worker, n, a.Drain)
		return nil, nil
	case "POST sessions/" + worker.sid + "/beat":
		if sid == "" || sid != worker.sid {
			return nil, stale()
		}
		var beat api.Beat
		if len(b) > 0 {
			if e := decode(b, &beat); e != nil {
				return nil, e
			}
		}
		worker.allowance = beat.Allowance.Fresh(n)
		if j := worker.active; j != nil && j.State == "offered" && worker.allowance.Block(worker.reserve) != "" {
			s.release(j, n)
		}
		worker.seen = n
		return worker.status(n), nil
	case "GET offers":
		seconds, _ := strconv.Atoi(r.URL.Query().Get("wait"))
		end := time.Now().Add(time.Duration(min(20, max(0, seconds))) * time.Second)
		for {
			if sid == "" || sid != worker.sid {
				return nil, stale()
			}
			n = s.Now().UTC()
			s.tick(n)
			if worker.draining || !n.Before(worker.until) {
				return nil, stale()
			}
			s.schedule(n)
			if j := worker.active; j != nil && j.State == "offered" {
				return api.Offer{ID: j.ID, Attempt: j.Attempt, Expires: j.expires}, nil
			}
			if !time.Now().Before(end) {
				return nil, nil
			}
			s.mu.Unlock()
			select {
			case <-r.Context().Done():
				s.mu.Lock()
				return nil, nil
			case <-time.After(200 * time.Millisecond):
			}
			s.mu.Lock()
		}
	}
	parts := strings.Split(path, "/")
	if len(parts) < 2 || len(parts) > 3 || parts[0] != "jobs" {
		return nil, missing
	}
	j := s.find(parts[1])
	if j == nil {
		return nil, missing
	}
	action := r.Method
	if len(parts) == 3 {
		action += " " + parts[2]
	}
	switch action {
	case "GET", "GET events", "GET result", "POST cancel":
		if owner != j.requester {
			return nil, missing
		}
		switch action {
		case "GET":
			return j.Job, nil
		case "POST cancel":
			if j.State == "running" || j.State == "offered" || j.State == "queued" {
				s.finish(j, n, "cancelled")
			}
			return j.Job, nil
		case "GET events":
			after, _ := strconv.Atoi(r.URL.Query().Get("after"))
			draft := ""
			if r.URL.Query().Get("preview") == "1" {
				draft = j.draft
			}
			return api.Events{Draft: draft, State: j.State, Cursor: len(j.events), Events: j.events[min(len(j.events), max(0, after)):]}, nil
		case "GET result":
			if j.Digest == "" {
				return nil, api.Check(false, 409, "result unavailable")
			}
			return j.result, nil
		}
	}
	if sid == "" || sid != worker.sid || j.sid != sid || j.Worker != owner {
		return nil, missing
	}
	if action == "POST accept" {
		var a api.Claim
		if e := decode(b, &a); e != nil {
			return nil, e
		}
		return j.accept(worker, a.Attempt, n)
	}
	if j.lease != api.Hash([]byte(r.Header.Get("X-Lease"))) || r.Header.Get("X-Attempt") != strconv.Itoa(j.Attempt) || j.State != "running" && !(action == "PUT result" && j.State == "succeeded") {
		return nil, stale()
	}
	switch action {
	case "GET input":
		return j.input, nil
	case "POST renew":
		j.expires = n.Add(45 * time.Second)
		return j.expires, nil
	case "POST fail":
		s.finish(j, n, "failed")
		return nil, nil
	case "POST preview":
		var draft string
		if decode(b, &draft) != nil || !runner.ValidDraft(draft) {
			return nil, api.Check(false, 400, "invalid draft")
		}
		j.draft = draft
		return nil, nil
	case "POST events":
		var kind string
		if decode(b, &kind) != nil || kind != "validating patch" && kind != "reviewing files" {
			return nil, api.Check(false, 400, "unknown event")
		}
		j.event(n, kind)
		return nil, nil
	case "PUT result":
		var result api.Result
		if e := decode(b, &result); e != nil {
			return nil, e
		}
		if j.State == "running" {
			// Do not hold the scheduler lock during replay or Git verification.
			input, attempt := j.input, j.Attempt
			s.mu.Unlock()
			expected, e := runner.Rebuild(input, attempt, result)
			valid := e == nil && reflect.DeepEqual(expected, result)
			if valid && result.Diff != "" {
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				valid = artifact.CheckPatch(ctx, input.Files, result.Diff) == nil
				cancel()
			}
			s.mu.Lock()
			n = s.Now().UTC()
			s.tick(n)
			if !valid {
				return nil, api.Check(false, 400, "invalid result")
			}
			if worker.sid != sid || j.Attempt != attempt {
				return nil, stale()
			}
		}
		e := s.publish(j, result, n)
		return j.Job, e
	}
	return nil, missing
}
