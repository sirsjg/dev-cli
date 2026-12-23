package main

import (
	"bufio"
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"devpool/internal/chat"
	"devpool/internal/runner"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
)

const help = `dev agents · local prototype
  login | logout | doctor [--provider NAME]  DEV_USER defaults to alice
  allowance --provider codex|claude [--json]  Read local limits
  claude                                    Start Claude with session status line
  code [--worker NAME] [--provider NAME] [--path PATH] [--mode review|patch]
  forget-project                           Revoke local checkout approval
  status [--watch] [--json]
  share [--provider fake|codex|claude] [--for 2h] [--daily-minutes 120] [--delay 1s]
        Live profiles require --use-local-login --jobs N [--reserve-pct 20]
  unshare [--drain]
  run --path PATH [--mode review|patch] [--worker NAME] [--timeout 8m]
      [--provider fake|codex|claude] [--yes] [--wait] [--key KEY] "prompt"
  logs ID [--follow] | cancel ID | result ID [--out ./review]`

type exit int

func (e exit) Error() string { return "" }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	e := run(ctx, os.Args[1:])
	stop()
	if e == nil || errors.Is(e, context.Canceled) {
		return
	}
	if code, ok := e.(exit); ok {
		os.Exit(int(code))
	}
	fmt.Fprintln(os.Stderr, e)
	var failure *api.Error
	if errors.As(e, &failure) {
		switch failure.Code {
		case 401, 403, 404:
			os.Exit(4)
		case 429, 503:
			os.Exit(3)
		case 409:
			os.Exit(1)
		}
	}
	os.Exit(2)
}

func run(ctx context.Context, args []string) error {
	if len(args) < 2 || args[0] != "agents" || args[1] == "--help" {
		fmt.Println(help)
		if len(args) > 0 && args[0] != "agents" && args[0] != "--help" {
			return exit(2)
		}
		return nil
	}
	cmd, args := args[1], args[2:]
	switch cmd {
	case "code":
		if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
			return chat.Run(ctx, api.Client{}, args)
		}
	case "claude", "claude-statusline":
		if len(args) > 0 {
			return exit(2)
		}
		if cmd == "claude" {
			return runner.ClaudeSession(ctx)
		}
		return runner.CaptureClaude(os.Stdin)
	case "allowance":
		f := flag.NewFlagSet(cmd, flag.ContinueOnError)
		profile := f.String("provider", "", "codex or claude")
		asJSON := f.Bool("json", false, "print JSON")
		if f.Parse(args) != nil || f.NArg() != 0 || (*profile != "codex" && *profile != "claude") {
			return fmt.Errorf("use allowance --provider codex|claude")
		}
		a := runner.ReadAllowance(ctx, *profile)
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(a)
		}
		fmt.Println(*profile, "remaining ·", a.String())
		if a == nil && *profile == "claude" {
			fmt.Println("Start dev agents claude and wait for a response to populate the status line.")
		}
		if a != nil {
			fmt.Println("Observed", a.At.Local().Format(time.RFC3339))
			for i, w := range []*api.Window{a.Five, a.Week} {
				if w != nil {
					fmt.Println([]string{"5h", "7d"}[i], "resets", w.Reset.Local().Format(time.RFC3339))
				}
			}
		}
		return nil
	}
	if cmd == "forget-project" {
		if len(args) != 0 || !api.ValidOwner(api.Owner()) {
			return errors.New("expected a valid DEV_USER and no arguments")
		}
		root, err := artifact.Git(ctx, ".", "rev-parse", "--show-toplevel")
		if err != nil {
			return err
		}
		if err = artifact.ForgetProject(root); err != nil {
			return err
		}
		fmt.Println("Local project approval removed")
		return nil
	}
	if cmd == "share" {
		return runner.Share(ctx, args)
	}
	c, e := api.Connect(cmd == "login")
	if e != nil {
		return e
	}
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	invalid := fmt.Errorf("invalid arguments\n%s", help)
	switch cmd {
	case "code":
		return chat.Run(ctx, c, args)
	case "login":
		if len(args) != 0 {
			return invalid
		}
		var key string
		if e = c.Call(ctx, "POST", "login", nil, &key); e != nil {
			return e
		}
		if e = os.WriteFile(api.Path("login"), []byte(key), 0600); e != nil {
			return e
		}
		fmt.Println("Local demo identity ·", api.Owner())
		return nil
	case "logout":
		if len(args) != 0 {
			return invalid
		}
		e = c.Call(ctx, "POST", "logout", nil, nil)
		os.Remove(api.Path("login"))
		return e
	case "doctor", "status":
		profile := f.String("provider", "fake", "check login for codex or claude")
		watch := f.Bool("watch", false, "refresh every five seconds")
		asJSON := f.Bool("json", false, "JSON roster")
		if f.Parse(args) != nil || f.NArg() != 0 {
			return invalid
		}
		for {
			var roster []api.Status
			if e = c.Call(ctx, "GET", "workers", nil, &roster); e != nil {
				return e
			}
			if cmd == "doctor" {
				fmt.Println("OK  Local broker and pool login ·", api.Owner())
				if head, err := artifact.Git(ctx, ".", "rev-parse", "--verify", "HEAD"); err == nil {
					root, err := artifact.Git(ctx, ".", "rev-parse", "--show-toplevel")
					if err != nil {
						return err
					}
					id, err := artifact.CurrentProject(root)
					if err != nil {
						return err
					}
					checked, err := artifact.CheckProject(ctx, c, id, head)
					if err != nil {
						return err
					}
					if checked {
						fmt.Printf("OK  Approved revision · %.12s\n", head)
					} else {
						fmt.Println("Revision check unavailable on this broker")
					}
				}
				if *profile != "fake" {
					tool, e := runner.CheckLogin(ctx, *profile)
					if e != nil {
						return e
					}
					fmt.Println("OK  Local login ·", tool)
					fmt.Println("Provider remaining ·", runner.ReadAllowance(ctx, *profile).String())
				} else {
					fmt.Println("OK  Built-in fake profile")
				}
				fmt.Println("Billing unverified · no VM isolation")
				return nil
			}
			if *asJSON {
				json.NewEncoder(os.Stdout).Encode(roster)
			} else {
				if *watch {
					fmt.Print("\033[2J\033[H")
				}
				display(roster)
			}
			if !*watch {
				return nil
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(5 * time.Second):
			}
		}
	case "unshare":
		drain := f.Bool("drain", false, "finish active work")
		if f.Parse(args) != nil || f.NArg() != 0 {
			return invalid
		}
		return c.Call(ctx, "POST", "sessions/current/stop", api.Stop{Drain: *drain}, nil)
	case "run":
		return submit(ctx, c, args)
	case "logs", "result", "cancel":
		if len(args) == 0 || !strings.HasPrefix(args[0], "job_") || strings.ContainsAny(args[0], "/?#%") {
			return invalid
		}
		path := "jobs/" + args[0]
		if cmd == "cancel" {
			if len(args) != 1 {
				return invalid
			}
			var j api.Job
			if e = c.Call(ctx, "POST", path+"/cancel", nil, &j); e == nil {
				fmt.Println(j.ID, j.State)
			}
			return e
		}
		if cmd == "logs" {
			follow := f.Bool("follow", false, "follow events")
			if f.Parse(args[1:]) != nil || f.NArg() != 0 {
				return invalid
			}
			return logs(ctx, c, path, *follow)
		}
		out := f.String("out", "review", "new directory")
		if f.Parse(args[1:]) != nil || f.NArg() != 0 {
			return invalid
		}
		return download(ctx, c, path, *out)
	}
	return invalid
}

func display(rows []api.Status) {
	fmt.Print("Agent Pool   |   Local broker reachable   |   Demo Team\n\n")
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 4, ' ', 0)
	counts := map[string]int{}
	fmt.Fprintln(w, "DEVELOPER\tPROVIDER\tSTATUS\tTIME LEFT\tJOBS LEFT\tPLAN LEFT\tREASON")
	for _, r := range rows {
		pct := "-"
		if r.Capacity != nil {
			pct = fmt.Sprintf("%d%%", *r.Capacity)
		}
		jobs := "-"
		if r.Jobs != nil {
			jobs = strconv.Itoa(*r.Jobs)
		}
		plan := "-"
		if r.State != "Offline" && r.Provider != "fake" {
			plan = r.Allowance.String()
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Owner, r.ProviderLabel(), r.State, pct, jobs, plan, r.Reason)
		counts[r.State]++
	}
	w.Flush()
	fmt.Printf("\n%d developers   |   %d sharing   |   %d unavailable   |   %d offline\n", len(rows), counts["Sharing"], counts["Not available"], counts["Offline"])
}

func submit(ctx context.Context, c api.Client, args []string) error {
	f := flag.NewFlagSet("run", flag.ContinueOnError)
	var t api.Task
	f.StringVar(&t.Provider, "provider", "fake", "fake, codex or claude")
	f.StringVar(&t.Worker, "worker", "", "named owner")
	f.StringVar(&t.Mode, "mode", "review", "review or patch")
	f.Func("path", "tracked file or directory (repeatable)", func(p string) error { t.Paths = append(t.Paths, p); return nil })
	d := f.Duration("timeout", 8*time.Minute, "job duration")
	yes := f.Bool("yes", false, "skip confirmation")
	wait := f.Bool("wait", false, "follow job")
	f.StringVar(&c.Key, "key", api.ID(), "submission key")
	if f.Parse(args) != nil || f.NArg() != 1 || *d%time.Second != 0 {
		return fmt.Errorf("expected whole seconds and one prompt")
	}
	t.Prompt = f.Arg(0)
	t.Timeout = int(*d / time.Second)
	clean, e := artifact.Git(ctx, ".", "status", "--porcelain", "--untracked-files=normal")
	if e != nil || clean != "" {
		return fmt.Errorf("run from a clean Git checkout")
	}
	root, e := artifact.Git(ctx, ".", "rev-parse", "--show-toplevel")
	if e != nil {
		return e
	}
	t.Repo, e = artifact.CurrentProject(root)
	if e != nil {
		return e
	}
	t.Commit, e = artifact.Git(ctx, ".", "rev-parse", "HEAD")
	if e != nil || !artifact.Valid(t) {
		return fmt.Errorf("invalid input · check --path, prompt, worker, timeout and provider")
	}
	if _, e = artifact.CheckProject(ctx, c, t.Repo, t.Commit); e != nil {
		return e
	}
	label := t.Repo
	if label != artifact.DefaultProject {
		label = strconv.Quote(filepath.Base(root))
	}
	fmt.Printf("%s @ %.12s · %s %s · %s · %s\n", label, t.Commit, t.Provider, t.Mode, strings.Join(t.Paths, ", "), *d)
	if !*yes {
		info, _ := os.Stdin.Stat()
		if info.Mode()&os.ModeCharDevice == 0 {
			return fmt.Errorf("non-interactive submission requires --yes")
		}
		fmt.Print("Submit? [y/N] ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if !strings.EqualFold(strings.TrimSpace(line), "y") {
			return exit(5)
		}
	}
	if e = os.WriteFile(api.Path("last-key"), []byte(c.Key), 0600); e != nil {
		return e
	}
	var j api.Job
	if e = c.Call(ctx, "POST", "jobs", t, &j); e != nil {
		return e
	}
	fmt.Println(j.ID, j.State)
	if *wait {
		return logs(ctx, c, "jobs/"+j.ID, true)
	}
	return nil
}

func logs(ctx context.Context, c api.Client, path string, follow bool) error {
	cursor := 0
	for {
		var page api.Events
		if e := c.Call(ctx, "GET", path+"/events?after="+strconv.Itoa(cursor), nil, &page); e != nil {
			return e
		}
		for _, ev := range page.Events {
			fmt.Println(ev.At.Format(time.RFC3339), ev.Kind)
		}
		cursor = page.Cursor
		if !follow {
			return nil
		}
		switch page.State {
		case "succeeded":
			return nil
		case "failed", "lost":
			return exit(1)
		case "cancelled":
			return exit(5)
		case "expired":
			return exit(6)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(350 * time.Millisecond):
		}
	}
}

func download(ctx context.Context, c api.Client, path, out string) error {
	var j api.Job
	var r api.Result
	if e := c.Call(ctx, "GET", path, nil, &j); e != nil {
		return e
	}
	if e := c.Call(ctx, "GET", path+"/result", nil, &r); e != nil {
		return e
	}
	if r.Base != j.Commit || j.Digest != api.Digest(r) {
		return fmt.Errorf("result integrity check failed")
	}
	head, e := artifact.Git(ctx, ".", "rev-parse", "HEAD")
	if e != nil || head != r.Base {
		return fmt.Errorf("check out original base %s before downloading", r.Base)
	}
	if e = os.Mkdir(out, 0700); e != nil {
		return e
	}
	manifest, _ := json.MarshalIndent(r, "", "  ")
	files := map[string]string{"summary.txt": r.Summary, "manifest.json": string(manifest) + "\n"}
	if r.Diff != "" {
		files["change.diff"] = r.Diff
	}
	for name, data := range files {
		if e = os.WriteFile(filepath.Join(out, name), []byte(data), 0600); e != nil {
			return e
		}
	}
	fmt.Println(strings.TrimSpace(r.Summary))
	fmt.Printf("Worker %s · %s · tests %s\n", j.Worker, r.Tool, r.Tests)
	if r.Usage != nil {
		fmt.Printf("Reported tokens · %d input · %d output\n", r.Usage.Input, r.Usage.Output)
	}
	fmt.Println("Saved to", out)
	return nil
}
