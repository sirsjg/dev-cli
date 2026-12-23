package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

var DefaultOwners = []string{"alice", "bob", "carol", "dave", "eve", "frank", "grace"}

// Owner IDs are also used as file names on case-insensitive hosts.
var ownerPattern = regexp.MustCompile("^[a-z][a-z0-9_-]{0,31}$")

func ValidOwner(name string) bool { return ownerPattern.MatchString(name) }

func ID() string { return rand.Text() }

func Hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func Digest(v any) string { b, _ := json.Marshal(v); return Hash(b) }

type Revision struct {
	Repo   string `json:"repo,omitempty"`
	Commit string `json:"commit"`
}

type Task struct {
	Repo     string   `json:"repo"`
	Commit   string   `json:"commit"`
	Paths    []string `json:"paths"`
	Mode     string   `json:"mode"`
	Provider string   `json:"provider"`
	Worker   string   `json:"worker,omitempty"`
	Timeout  int      `json:"timeout_s"`
	Prompt   string   `json:"prompt"`
}

type File struct {
	Path string `json:"path"`
	Data string `json:"data"`
	SHA  string `json:"sha256"`
}

type Input struct {
	Task  Task   `json:"task"`
	Files []File `json:"files"`
}

func Provider(name string) bool { return name == "fake" || name == "codex" || name == "claude" }

type Usage struct {
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
}
type Edit struct {
	Path string `json:"path"`
	Old  string `json:"old"`
	New  string `json:"new"`
}
type Result struct {
	Edit     *Edit             `json:"edit,omitempty"`
	Usage    *Usage            `json:"usage,omitempty"`
	Base     string            `json:"base"`
	Summary  string            `json:"summary"`
	Diff     string            `json:"diff,omitempty"`
	Provider string            `json:"provider"`
	Tool     string            `json:"tool_version"`
	Tests    string            `json:"tests"`
	Attempt  int               `json:"attempt"`
	Digests  map[string]string `json:"digests"`
}

type Status struct {
	Allowance *Allowance `json:"allowance,omitempty"`
	Reserve   *int       `json:"reserve_pct,omitempty"`
	Jobs      *int       `json:"jobs_left,omitempty"`
	Owner     string     `json:"owner"`
	Provider  string     `json:"provider"`
	State     string     `json:"state"`
	Reason    string     `json:"reason"`
	Free      int        `json:"free_slots"`
	Capacity  *int       `json:"capacity_pct"`
	Seen      *time.Time `json:"last_seen_at"`
}

// ProviderLabel also handles older brokers that default idle slots to fake.
func (s Status) ProviderLabel() string {
	if s.Provider == "" || (s.State == "Offline" && s.Reason == "no session") {
		return "—"
	}
	return s.Provider
}

type Job struct {
	ID      string    `json:"id"`
	State   string    `json:"state"`
	Version int       `json:"version"`
	Created time.Time `json:"created_at"`
	Updated time.Time `json:"updated_at"`
	Worker  string    `json:"worker,omitempty"`
	Attempt int       `json:"attempt"`
	Commit  string    `json:"commit"`
	Digest  string    `json:"result_digest,omitempty"`
}

type Event struct {
	Seq  int       `json:"seq"`
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
}

type Events struct {
	Draft  string  `json:"draft,omitempty"`
	Events []Event `json:"events"`
	Cursor int     `json:"cursor"`
	State  string  `json:"state"`
}

type Share struct {
	Allowance *Allowance `json:"allowance,omitempty"`
	Reserve   *int       `json:"reserve_pct,omitempty"`
	Jobs      int        `json:"jobs"`
	Profile   string     `json:"profile"`
	Until     time.Time  `json:"share_until"`
	Daily     int        `json:"daily_seconds"`
}

type Session struct {
	ID        string `json:"session_id"`
	Heartbeat int    `json:"heartbeat_s"`
}

type Stop struct {
	Drain bool `json:"drain"`
}

type Offer struct {
	ID      string    `json:"job_id"`
	Attempt int       `json:"attempt"`
	Expires time.Time `json:"expires_at"`
}

type Claim struct {
	Attempt int `json:"attempt"`
}

type Lease struct {
	Token    string    `json:"lease"`
	Deadline time.Time `json:"deadline"`
	Manifest string    `json:"manifest_digest"`
}

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	ID      string `json:"request_id"`
	Retry   bool   `json:"retryable"`
}

func (e *Error) Error() string { return e.Message }

func Check(ok bool, code int, msg string) error {
	if !ok {
		return &Error{code, msg, ID(), code == 503 || code == 429}
	}
	return nil
}

func Dir() string {
	if s := os.Getenv("POOL_HOME"); s != "" {
		return s
	}
	d, _ := os.UserHomeDir()
	return filepath.Join(d, ".devpool")
}

func Owner() string {
	if s := os.Getenv("DEV_USER"); s != "" {
		return s
	}
	return "alice"
}

func Path(name string) string { return filepath.Join(Dir(), Owner()+"."+name) }

type Client struct {
	URL, Token, Session, Lease, Key string
	Attempt                         int
}

type Config struct{ URL, Token string }

func Connect(login bool) (Client, error) {
	var c Client
	if !ValidOwner(Owner()) {
		return c, Check(false, 403, "invalid DEV_USER (use a lowercase machine name)")
	}
	b, err := os.ReadFile(Path("config"))
	if os.IsNotExist(err) {
		return c, Check(false, 503, "missing pool configuration: "+Path("config"))
	}
	var cfg Config
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		return c, Check(false, 503, "Pool unreachable — start poold")
	}
	c.URL = cfg.URL
	if login {
		c.Token = cfg.Token
	} else {
		b, err = os.ReadFile(Path("login"))
		if err != nil {
			return c, Check(false, 401, "run dev agents login")
		}
		c.Token = string(b)
	}
	return c, nil
}

var transport = &http.Client{Timeout: 25 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c Client) Call(ctx context.Context, method, path string, in, out any) error {
	var buf bytes.Buffer
	if in != nil {
		if err := json.NewEncoder(&buf).Encode(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+"/v1/"+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("X-Session", c.Session)
	req.Header.Set("X-Lease", c.Lease)
	req.Header.Set("X-Attempt", fmt.Sprint(c.Attempt))
	req.Header.Set("Idempotency-Key", c.Key)
	resp, err := transport.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return Check(false, 503, "Pool unreachable")
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	if resp.StatusCode >= 300 {
		var e Error
		if dec.Decode(&e) != nil {
			return Check(false, 503, "Pool unreachable")
		}
		// Older brokers collapsed policy and revision failures into one error.
		if t, ok := in.(Task); ok && e.Message == "invalid scope, unsafe content or unpublished commit on main" {
			e.Message = fmt.Sprintf("broker rejected %.12s. Check the approved repository and main history, then the selected files. This broker cannot report the specific reason", t.Commit)
		}
		return &e
	}
	if out != nil && resp.StatusCode != 204 {
		return dec.Decode(out)
	}
	return nil
}
