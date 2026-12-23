package runner

import (
	"bufio"
	"context"
	"devpool/internal/api"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func window(used *float64, reset int64) *api.Window {
	if used == nil || *used < 0 || *used > 100 || reset <= 0 {
		return nil
	}
	return &api.Window{Left: 100 - *used, Reset: time.Unix(reset, 0).UTC()}
}

type codexWindow struct {
	Used     *float64 `json:"usedPercent"`
	Duration int      `json:"windowDurationMins"`
	Reset    int64    `json:"resetsAt"`
}

func codexLimits(data []byte, now time.Time) *api.Allowance {
	var r struct {
		RateLimits struct{ Primary, Secondary codexWindow }
	}
	if json.Unmarshal(data, &r) != nil {
		return nil
	}
	a := &api.Allowance{At: now}
	for _, w := range []codexWindow{r.RateLimits.Primary, r.RateLimits.Secondary} {
		switch w.Duration {
		case 300:
			a.Five = window(w.Used, w.Reset)
		case 10080:
			a.Week = window(w.Used, w.Reset)
		}
	}
	return a.Fresh(now)
}

// Ask the installed app server over stdio. No conversation or model call.
func readCodex(ctx context.Context) *api.Allowance {
	ctx, done := context.WithTimeout(ctx, 7*time.Second)
	defer done()
	dir, e := os.MkdirTemp("", "pool-limits-")
	if e != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	cmd := command(ctx, dir, "codex", "app-server", "--stdio")
	in, e := cmd.StdinPipe()
	if e != nil {
		return nil
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		return nil
	}
	if cmd.Start() != nil {
		return nil
	}
	defer func() { in.Close(); done(); cmd.Wait() }()
	if _, e = fmt.Fprintln(in, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"dev_pool","version":"1.0"}}}`); e != nil {
		return nil
	}
	scanner := bufio.NewScanner(io.LimitReader(out, 2<<20))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var msg struct {
			ID     int
			Result json.RawMessage
		}
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue
		}
		switch msg.ID {
		case 1:
			if len(msg.Result) == 0 {
				return nil
			}
			if _, e = fmt.Fprintln(in, `{"method":"initialized"}
{"id":2,"method":"account/rateLimits/read"}`); e != nil {
				return nil
			}
		case 2:
			return codexLimits(msg.Result, time.Now().UTC())
		}
	}
	return nil
}

type claudeWindow struct {
	Used  *float64 `json:"used_percentage"`
	Reset int64    `json:"resets_at"`
}

func claudeLimits(in io.Reader, now time.Time) (*api.Allowance, error) {
	var payload struct {
		Limits struct {
			Five claudeWindow `json:"five_hour"`
			Week claudeWindow `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if json.NewDecoder(io.LimitReader(in, 1<<20)).Decode(&payload) != nil {
		return nil, errors.New("invalid status line input")
	}
	f, w := payload.Limits.Five, payload.Limits.Week
	a := &api.Allowance{At: now, Five: window(f.Used, f.Reset), Week: window(w.Used, w.Reset)}
	return a.Fresh(now), nil
}

// Persist only the limit windows. The status line payload can contain local paths.
func CaptureClaude(in io.Reader) error {
	a, e := claudeLimits(in, time.Now().UTC())
	if e != nil {
		return e
	}
	fmt.Println("Claude remaining ·", a.String())
	if a == nil {
		return nil
	}
	if e = os.MkdirAll(api.Dir(), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(api.Dir(), ".usage-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(a)
	if closeErr := f.Close(); e != nil {
		return e
	} else if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(api.Dir(), "claude-usage.json"))
}

// Scope the status line to one interactive invocation. No settings file edits.
func ClaudeSession(ctx context.Context) error {
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	quoted := "'" + strings.ReplaceAll(exe, "'", "'\\''") + "'"
	settings, _ := json.Marshal(map[string]any{"statusLine": map[string]string{"type": "command", "command": quoted + " agents claude-statusline"}})
	cmd := exec.CommandContext(ctx, "claude", "--settings", string(settings))
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func ReadAllowance(ctx context.Context, profile string) *api.Allowance {
	switch profile {
	case "codex":
		return readCodex(ctx)
	case "claude":
		var a api.Allowance
		b, e := os.ReadFile(filepath.Join(api.Dir(), "claude-usage.json"))
		if e == nil && json.Unmarshal(b, &a) == nil {
			return a.Fresh(time.Now().UTC())
		}
	}
	return nil
}
