package live

import (
	"context"
	"regexp"
	"strings"
	"time"

	"nimbleterminal.dev/ntrecord/render"
)

// defaultWaitTimeout applies when a wait names no timeout.
const defaultWaitTimeout = 30 * time.Second

func (sv *Server) lastScreen() string {
	res, e := sv.screen(ScreenArgs{})
	if e != nil {
		return ""
	}
	s := strings.Join(trimTrailing(res.Lines), "\n")
	if len(s) > 800 {
		s = s[len(s)-800:]
	}
	return s
}

// wait returns when its one condition holds: text matches the screen (or a
// region, or the cursor line), the screen stays unchanged for Stable, a
// program status matches, or the program exits.
func (sv *Server) wait(ctx context.Context, a WaitArgs) (any, *Error) {
	conds := 0
	for _, set := range []bool{a.Text != "", a.Stable > 0, a.Status != nil, a.Exit} {
		if set {
			conds++
		}
	}
	if conds != 1 {
		return nil, Errorf(CodeBadRequest, "wait: give exactly one of text, stable, status or exit")
	}
	var re *regexp.Regexp
	if a.Text != "" {
		var err error
		if re, err = regexp.Compile(a.Text); err != nil {
			return nil, Errorf(CodeBadRequest, "wait: text /%s/: %v", a.Text, err)
		}
	}
	if re != nil {
		if _, e := sv.screen(ScreenArgs{Scope: a.Scope, Region: a.Region}); e != nil {
			return nil, e // a region outside the screen will never match
		}
	}
	timeout := time.Duration(a.Timeout)
	if timeout <= 0 {
		timeout = defaultWaitTimeout
	}
	what := describe(a)
	ch, unsub := sv.subscribe()
	defer func() { unsub() }()
	check := func() (WaitResult, bool) {
		switch {
		case re != nil:
			res, e := sv.screen(ScreenArgs{Scope: a.Scope, Region: a.Region})
			if e != nil {
				return WaitResult{}, false
			}
			if m := re.FindString(strings.Join(res.Lines, "\n")); m != "" || re.MatchString(strings.Join(res.Lines, "\n")) {
				return WaitResult{Rev: res.Rev, Matched: m}, true
			}
		case a.Status != nil:
			var matched bool
			var rev uint64
			sv.s.View(func(r *render.Renderer, rv uint64) error {
				rev = rv
				for _, st := range r.ProgramStatuses() {
					if (a.Status.State == "" || a.Status.State == st.State) && (a.Status.App == "" || a.Status.App == st.App) &&
						(a.Status.ID == "" || a.Status.ID == st.ID) && (a.Status.Kind == "" || a.Status.Kind == st.Kind) {
						matched = true
					}
				}
				return nil
			})
			return WaitResult{Rev: rev}, matched
		}
		return WaitResult{}, false
	}
	exited := func() (any, *Error) {
		code := exitCode(sv.s.ExitErr())
		if a.Exit {
			return WaitResult{Rev: sv.s.Rev(), Exit: &code}, nil
		}
		if res, ok := check(); ok {
			return res, nil
		}
		return nil, Errorf(CodeExited, "the program exited (status %d) while waiting for %s; last screen:\n%s", code, what, sv.lastScreen())
	}
	if res, ok := check(); ok {
		return res, nil
	}
	select {
	case <-sv.s.Done():
		return exited()
	default:
	}
	lastRev := sv.s.Rev()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	var stable *time.Timer
	var stableC <-chan time.Time
	if a.Stable > 0 {
		stable = time.NewTimer(time.Duration(a.Stable))
		defer stable.Stop()
		stableC = stable.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil, Errorf(CodeInternal, "the client went away")
		case <-deadline.C:
			return nil, Errorf(CodeTimeout, "wait timed out after %s for %s; last screen:\n%s", timeout, what, sv.lastScreen())
		case <-stableC:
			return WaitResult{Rev: sv.s.Rev()}, nil
		case <-sv.s.Done():
			return exited()
		case e, ok := <-ch:
			if !ok {
				// Dropped for falling behind: events since then are lost, so
				// resubscribe and look at the screen as it is now.
				unsub()
				ch, unsub = sv.subscribe()
				if rev := sv.s.Rev(); stable != nil && rev != lastRev {
					lastRev = rev
					stable.Reset(time.Duration(a.Stable))
				}
				if res, ok := check(); ok {
					return res, nil
				}
				continue
			}
			if e.Kind != "rev" {
				continue
			}
			lastRev = e.Rev
			if stable != nil {
				stable.Reset(time.Duration(a.Stable))
			}
			if res, ok := check(); ok {
				return res, nil
			}
		}
	}
}

func describe(a WaitArgs) string {
	switch {
	case a.Text != "":
		return "/" + a.Text + "/"
	case a.Stable > 0:
		return "the screen to stay unchanged for " + time.Duration(a.Stable).String()
	case a.Status != nil:
		return "a matching program status"
	default:
		return "the program to exit"
	}
}
