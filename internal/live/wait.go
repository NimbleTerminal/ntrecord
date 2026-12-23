package live

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"nimbleterminal.dev/ntrecord/internal/record"
	wire "nimbleterminal.dev/ntrecord/live"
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
	if note := wire.ImagesNote(res.Images); note != "" {
		s += "\n(" + note + ")"
	}
	return s
}

// wait returns when its one condition holds: text matches the screen (or a
// region, or the cursor line), the screen stays unchanged for Stable, a
// program status matches, or the program exits.
func (sv *Server) wait(ctx context.Context, a WaitArgs) (any, *Error) {
	conds := 0
	if e := notNegative("stable", &a.Stable); e != nil {
		return nil, e
	}
	for _, set := range []bool{a.Text != "", a.Stable > 0, a.Status != nil, a.Exit} {
		if set {
			conds++
		}
	}
	if conds != 1 {
		return nil, Errorf(CodeBadRequest, "wait: give exactly one of text, stable, status or exit")
	}
	if a.Text == "" && (a.Scope != "" || a.Region != nil) {
		return nil, Errorf(CodeBadRequest, "wait: scope and region go with text")
	}
	if a.After != nil {
		if a.Text == "" && a.Status == nil {
			return nil, Errorf(CodeBadRequest, "wait: after goes with text or status")
		}
		if now := sv.s.Rev(); *a.After > now {
			return nil, Errorf(CodeBadRequest, "wait: after: rev %d has not happened yet (now %d)", *a.After, now)
		}
	}
	if e := notNegative("timeout", a.Timeout); e != nil {
		return nil, e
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
	timeout := defaultWaitTimeout
	if a.Timeout != nil {
		timeout = time.Duration(*a.Timeout)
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
			if a.After != nil {
				top := 0
				if a.Region != nil {
					top = a.Region.Row
				} else if a.Scope == "Line" {
					top = res.Cursor.Row
				}
				m, ok := sv.newMatch(re, res.Lines, top, *a.After, res.Rev)
				return WaitResult{Rev: res.Rev, Matched: m}, ok
			}
			if m := re.FindString(strings.Join(res.Lines, "\n")); m != "" || re.MatchString(strings.Join(res.Lines, "\n")) {
				return WaitResult{Rev: res.Rev, Matched: m}, true
			}
		case a.Status != nil:
			var matched bool
			var rev uint64
			var statuses []render.ProgramStatus
			sv.s.View(func(r *render.Renderer, rv uint64) error {
				rev, statuses = rv, r.ProgramStatuses()
				return nil
			})
			for _, st := range statuses {
				if (a.Status.State == "" || a.Status.State == st.State) && (a.Status.App == "" || a.Status.App == st.App) &&
					(a.Status.ID == "" || a.Status.ID == st.ID) && (a.Status.Kind == "" || a.Status.Kind == st.Kind) {
					matched = matched || a.After == nil || sv.statusChanged(st, *a.After, rev)
				}
			}
			return WaitResult{Rev: rev}, matched
		}
		return WaitResult{}, false
	}
	exited := func() (any, *Error) {
		code, sig := ExitStatus(sv.s.ExitErr())
		if a.Exit {
			return WaitResult{Rev: sv.s.Rev(), Exit: &code, Signal: sig}, nil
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

// newMatch finds a match of re in lines, which start at row top of revision
// rev, that touches a row whose text changed after revision after. That the
// screen changed is not enough: old text stays on it while something else
// does, such as an echoed key or a spinner.
func (sv *Server) newMatch(re *regexp.Regexp, lines []string, top int, after, rev uint64) (string, bool) {
	hist := sv.s.Between(after, rev)
	changed := func(row int) bool {
		if len(hist) == 0 || hist[0].Rev > after {
			return true // after is no longer kept: what changed is unknown
		}
		at := func(s record.Snapshot) string {
			if row < len(s.State.Lines) {
				return s.State.Lines[row]
			}
			return ""
		}
		for i := 1; i < len(hist); i++ {
			if at(hist[i]) != at(hist[i-1]) {
				return true
			}
		}
		return false
	}
	text := strings.Join(lines, "\n")
	for _, m := range re.FindAllStringIndex(text, -1) {
		first := top + strings.Count(text[:m[0]], "\n")
		last := first + strings.Count(text[m[0]:m[1]], "\n")
		for row := first; row <= last; row++ {
			if changed(row) {
				return text[m[0]:m[1]], true
			}
		}
	}
	return "", false
}

// statusChanged reports whether st, a status at revision rev, was reported
// or changed after revision after.
func (sv *Server) statusChanged(st render.ProgramStatus, after, rev uint64) bool {
	hist := sv.s.Between(after, rev)
	if len(hist) == 0 || hist[0].Rev > after {
		return true
	}
	for _, h := range hist {
		if !slices.Contains(h.State.Statuses, st) {
			return true
		}
	}
	return false
}

func describe(a WaitArgs) string {
	switch {
	case a.Text != "" && a.After != nil:
		return fmt.Sprintf("/%s/ on a row that changed after rev %d", a.Text, *a.After)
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
