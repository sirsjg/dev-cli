package runner

import (
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"errors"
	"flag"
	"fmt"
	"time"
)

func Share(parent context.Context, args []string) error {
	f := flag.NewFlagSet("share", flag.ContinueOnError)
	duration := f.Duration("for", 2*time.Hour, "sharing window")
	daily := f.Int("daily-minutes", 120, "UTC daily budget")
	provider := f.String("provider", "fake", "fake, codex or claude")
	jobs := f.Int("jobs", 0, "maximum live jobs, 1-100")
	reserveFlag := f.Int("reserve-pct", -1, "pause when a reported window is at or below this percentage (0-99) or unavailable")
	local := f.Bool("use-local-login", false, "authorise use of this computer’s provider login")
	delay := f.Duration("delay", time.Second, "simulate execution time")
	if f.Parse(args) != nil || f.NArg() != 0 || !api.Provider(*provider) || *duration <= 0 || *daily < 1 || *daily > 1440 || *delay < 0 {
		return api.Check(false, 400, "invalid share options")
	}
	live := *provider != "fake"
	var reserve *int
	if *reserveFlag != -1 {
		if !live || *reserveFlag < 0 || *reserveFlag > 99 {
			return api.Check(false, 400, "reserve-pct requires a live provider and 0-99")
		}
		reserve = reserveFlag
	}
	if live {
		if !*local || *jobs < 1 || *jobs > 100 {
			return api.Check(false, 400, "live sharing requires --use-local-login --jobs N (1-100)")
		}
		tool, err := CheckLogin(parent, *provider)
		if err != nil {
			return err
		}
		fmt.Printf("Using %s on this computer for up to %d jobs. Prompts and files go to the provider. Charges may apply.\n", tool, *jobs)
	} else if *local || *jobs != 0 {
		return api.Check(false, 400, "login and job limits are for live profiles only")
	}
	c, e := api.Connect(false)
	if e != nil {
		return e
	}
	allowance := ReadAllowance(parent, *provider)
	ctx, cancel := context.WithTimeout(parent, *duration)
	defer cancel()
	if live {
		fmt.Printf("Sharing provider limits with pool · %s remaining\n", allowance.String())
		if *provider == "claude" && allowance == nil {
			fmt.Println("Run dev agents claude in another terminal for Claude status line readings.")
		}
	}
	var session api.Session
	if e = c.Call(ctx, "POST", "sessions", api.Share{Allowance: allowance, Reserve: reserve, Jobs: *jobs, Profile: *provider, Until: time.Now().UTC().Add(*duration), Daily: *daily * 60}, &session); e != nil {
		return e
	}
	c.Session = session.ID
	defer func() {
		stop, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		c.Call(stop, "POST", "sessions/current/stop", api.Stop{}, nil)
	}()
	fmt.Printf("Sharing as %s · %s · %s · %d min/day · Ctrl-C to stop\n", api.Owner(), *provider, *duration, *daily)
	go func() {
		lastRead := time.Now()
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if *provider == "claude" || *provider == "codex" && time.Since(lastRead) >= 2*time.Minute {
					fresh := ReadAllowance(ctx, *provider)
					if fresh != nil || *provider == "claude" {
						allowance = fresh
					}
					lastRead = time.Now()
				}
				if c.Call(ctx, "POST", "sessions/"+c.Session+"/beat", api.Beat{Allowance: allowance.Fresh(time.Now().UTC())}, nil) != nil {
					cancel()
					return
				}
			}
		}
	}()
	for ctx.Err() == nil {
		var o api.Offer
		e = c.Call(ctx, "GET", "offers?wait=20", nil, &o)
		if e != nil {
			var failure *api.Error
			if ctx.Err() != nil || errors.As(e, &failure) && failure.Code == 409 {
				return nil
			}
			return e
		}
		if o.ID == "" {
			continue
		}
		fmt.Println(o.ID, "offered")
		if e = execute(ctx, c, o, *delay, *provider); e != nil {
			if live {
				return e
			}
			fmt.Println(o.ID, e)
		} else {
			fmt.Println(o.ID, "succeeded")
			if live {
				*jobs--
				if *jobs == 0 {
					return nil
				}
			}
		}
	}
	return nil
}

func execute(parent context.Context, c api.Client, o api.Offer, delay time.Duration, provider string) (err error) {
	path := "jobs/" + o.ID + "/"
	var l api.Lease
	if e := c.Call(parent, "POST", path+"accept", api.Claim{Attempt: o.Attempt}, &l); e != nil {
		return e
	}
	c.Lease = l.Token
	c.Attempt = o.Attempt
	ctx, cancel := context.WithDeadline(parent, l.Deadline)
	defer cancel()
	defer func() {
		if err != nil {
			fail, done := context.WithTimeout(parent, 3*time.Second)
			defer done()
			c.Call(fail, "POST", path+"fail", nil, nil)
		}
	}()
	var input api.Input
	if e := c.Call(ctx, "GET", path+"input", nil, &input); e != nil {
		return e
	}
	if api.Digest(input) != l.Manifest || input.Task.Provider != provider || !artifact.Valid(input.Task) {
		return fmt.Errorf("invalid manifest")
	}
	if provider != "fake" {
		size := 0
		for _, file := range input.Files {
			size += len(file.Data)
			if !artifact.ValidPath(file.Path) || api.Hash([]byte(file.Data)) != file.SHA || artifact.Sensitive(file.Data) || size > 64<<10 {
				return errors.New("invalid live input")
			}
		}
	}
	kind := "reviewing files"
	if input.Task.Mode == "patch" {
		kind = "validating patch"
	}
	if e := c.Call(ctx, "POST", path+"events", kind, nil); e != nil {
		return e
	}
	type outcome struct {
		result api.Result
		err    error
	}
	ready := make(chan outcome, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if provider == "fake" {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			r, e := Fake(input, o.Attempt)
			ready <- outcome{r, e}
		} else {
			// A missing preview route on an older broker must not fail a job.
			enabled := true
			r, e := invoke(ctx, input, o.Attempt, func(draft string) {
				if !enabled {
					return
				}
				send, done := context.WithTimeout(ctx, 750*time.Millisecond)
				defer done()
				enabled = c.Call(send, "POST", path+"preview", draft, nil) == nil
			})
			ready <- outcome{r, e}
		}
	}()
	defer func() { cancel(); <-finished }()

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	last := time.Now().UTC()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if time.Now().UTC().Sub(last) >= 30*time.Second {
				return fmt.Errorf("lease lost")
			}
			renew, done := context.WithTimeout(ctx, 10*time.Second)
			e := c.Call(renew, "POST", path+"renew", nil, nil)
			done()
			if e != nil {
				return e
			}
			last = time.Now().UTC()
		case out := <-ready:
			if time.Now().UTC().Sub(last) >= 30*time.Second || !time.Now().Before(l.Deadline) {
				return fmt.Errorf("lease lost")
			}
			if out.err != nil {
				return out.err
			}
			r := out.result
			return c.Call(ctx, "PUT", path+"result", r, nil)
		}
	}
}
