package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"nimbleterminal.dev/ntrecord/internal/record"
	"nimbleterminal.dev/ntrecord/render"
)

// inputOps change what the program receives: refused for interactive
// sessions, and logged with the screen they produced.
// inputOps act on the program, so a session a person drives refuses them.
// resize is one: the person's terminal owns the size.
var inputOps = map[string]bool{"key": true, "type": true, "paste": true, "mouse": true, "resize": true}

func (sv *Server) dispatch(ctx context.Context, conn int, req Request) Response {
	before := sv.s.Latest()
	result, e := sv.do(ctx, req)
	if e != nil {
		result = nil // a refusal carries no result
	} else if r, ok := result.(InputResult); ok {
		r.Before = before.Rev
		result = r
	}
	resp := Response{ID: req.ID, OK: e == nil, Result: result, Error: e}
	entry := LogEntry{At: sv.s.Elapsed(), Conn: conn, Request: req, Response: resp, RevBefore: before.Rev, RevAfter: sv.s.Rev()}
	if inputOps[req.Op] && e == nil {
		if res, se := sv.screen(ScreenArgs{}); se == nil {
			entry.ScreenBefore = trimTrailing(before.State.Lines)
			entry.ScreenAfter = trimTrailing(res.Lines)
			entry.RevAfter = res.Rev
		}
	}
	sv.log.Record(entry)
	return resp
}

func trimTrailing(lines []string) []string {
	n := len(lines)
	for n > 0 && lines[n-1] == "" {
		n--
	}
	return lines[:n]
}

func bind(req Request, v any) *Error {
	if err := req.Bind(v); err != nil {
		var e *Error
		if errors.As(err, &e) {
			return e
		}
		return Errorf(CodeBadRequest, "%v", err)
	}
	return nil
}

// noArgs are the ops that take no arguments: any field but id and op is an error.
var noArgs = map[string]bool{"hello": true, "images": true, "status": true, "keyframe": true}

func (sv *Server) do(ctx context.Context, req Request) (any, *Error) {
	if inputOps[req.Op] && sv.s.Interactive() {
		return nil, Errorf(CodeReadOnly, "%s: a person is driving this session; socket clients can observe but not send input", req.Op)
	}
	if noArgs[req.Op] {
		if e := bind(req, &struct{}{}); e != nil {
			return nil, e
		}
	}
	if inputOps[req.Op] {
		var a struct{ Settle *Duration }
		if json.Unmarshal(req.Args(), &a) == nil { // the op's own bind reports a bad one
			if e := notNegative("settle", a.Settle); e != nil {
				return nil, e
			}
		}
	}
	switch req.Op {
	case "hello":
		return HelloResult{Protocol: Protocol, Version: sv.opt.Version, Session: sv.opt.SessionID, Program: sv.opt.Program,
			Cols: sv.cols(), Rows: sv.rows(), Started: sv.started, Interactive: sv.s.Interactive()}, nil
	case "screen":
		var a ScreenArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.screen(a)
	case "diff":
		var a DiffArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.diff(a)
	case "shot":
		var a ShotArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.shot(a)
	case "images":
		var ps []render.Placement
		err := sv.s.View(func(r *render.Renderer, _ uint64) (e error) { ps, e = r.Placements(); return })
		if err != nil {
			return nil, Errorf(CodeInternal, "%v", err)
		}
		return ImagesResult{Images: wireImages(ps)}, nil
	case "status":
		var st []render.ProgramStatus
		sv.s.View(func(r *render.Renderer, _ uint64) error { st = r.ProgramStatuses(); return nil })
		return StatusResult{Statuses: wireStatuses(st)}, nil
	case "key":
		var a KeyArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.key(ctx, a)
	case "type":
		var a TypeArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.typeText(ctx, a)
	case "paste":
		var a PasteArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.input(a.Settle, func(r *render.Renderer) ([]byte, error) { return r.Paste(a.Text) })
	case "mouse":
		var a MouseArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		if a.Button == 0 && (a.Action == "click" || a.Action == "down" || a.Action == "up") {
			a.Button = 1
		}
		res, e := sv.input(a.Settle, func(r *render.Renderer) ([]byte, error) { return r.Mouse(a.Action, a.Row, a.Col, a.Button, a.Delta) })
		return res, e
	case "wait":
		var a WaitArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.wait(ctx, a)
	case "keyframe":
		return sv.keyframes.write(sv.s)
	case "mark":
		var a MarkArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		if a.Note == "" {
			return nil, Errorf(CodeBadRequest, "mark: note must not be empty")
		}
		if err := sv.s.Mark(a.Note); err != nil {
			return nil, Errorf(CodeInternal, "%v", err)
		}
		return RevResult{Rev: sv.s.Rev()}, nil
	case "export":
		var a ExportArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.export(a)
	case "scrollback":
		var a ScrollbackArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.scrollback(a)
	case "resize":
		var a ResizeArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.resize(a)
	case "stop":
		var a StopArgs
		if e := bind(req, &a); e != nil {
			return nil, e
		}
		return sv.stopProgram(a)
	}
	return nil, Errorf(CodeBadRequest, "unknown op %q", req.Op)
}

func (sv *Server) cols() (n int) {
	sv.s.View(func(r *render.Renderer, _ uint64) error { n = r.Cols; return nil })
	return
}

func (sv *Server) rows() (n int) {
	sv.s.View(func(r *render.Renderer, _ uint64) error { n = r.Rows; return nil })
	return
}

// checkScope refuses a scope that would be ignored or misread.
func checkScope(scope string, region *Region) *Error {
	switch scope {
	case "", "Screen":
	case "Line":
		if region != nil {
			return Errorf(CodeBadRequest, "scope Line is the cursor's row: give it or a region, not both")
		}
	default:
		return Errorf(CodeBadRequest, "scope %q: want Screen or Line", scope)
	}
	return nil
}

// notNegative refuses negative durations and counts.
func notNegative(name string, d *Duration) *Error {
	if d != nil && *d < 0 {
		return Errorf(CodeBadRequest, "%s %s: want 0s or more", name, time.Duration(*d))
	}
	return nil
}

func (sv *Server) screen(a ScreenArgs) (ScreenResult, *Error) {
	if e := checkScope(a.Scope, a.Region); e != nil {
		return ScreenResult{}, e
	}
	if a.Rev != nil {
		return sv.screenAt(*a.Rev, a)
	}
	var res ScreenResult
	var bad *Error
	err := sv.s.View(func(r *render.Renderer, rev uint64) error {
		res.Rev, res.Cols, res.Rows, res.Title = rev, r.Cols, r.Rows, r.Title()
		var e error
		c, e := r.Cursor()
		if e != nil {
			return e
		}
		res.Cursor = wireCursor(c)
		if res.AltScreen, e = r.AltScreen(); e != nil {
			return e
		}
		images, e := r.Placements()
		if e != nil {
			return e
		}
		res.Images = len(images)
		region := Region{}
		if a.Scope == "Line" {
			region = Region{Row: res.Cursor.Row, Rows: 1}
		} else if a.Region != nil {
			region = *a.Region
		}
		if bad = checkRegion(region, r.Cols, r.Rows); bad != nil {
			return nil
		}
		lines, runs, e := r.Cells(region.Row, region.Col, region.Rows, region.Cols)
		res.Lines = lines
		if a.Cells {
			res.Runs = wireRuns(runs)
		}
		return e
	})
	if bad != nil {
		return res, bad
	}
	if err != nil {
		return res, Errorf(CodeInternal, "%v", err)
	}
	res.Lines = nonNil(res.Lines)
	return res, nil
}

func checkRegion(g Region, cols, rows int) *Error {
	if g.Row < 0 || g.Col < 0 || g.Rows < 0 || g.Cols < 0 || g.Row >= rows || g.Col >= cols ||
		g.Row+g.Rows > rows || g.Col+g.Cols > cols {
		return Errorf(CodeBadRequest, "region %d,%d,%d,%d is outside the %dx%d screen", g.Row, g.Col, g.Rows, g.Cols, cols, rows)
	}
	return nil
}

// screenAt answers screen for a past revision from its snapshot.
func (sv *Server) screenAt(rev uint64, a ScreenArgs) (ScreenResult, *Error) {
	snap, ok := sv.s.Snapshot(rev)
	if !ok {
		if now := sv.s.Rev(); rev > now {
			return ScreenResult{}, Errorf(CodeBadRequest, "rev %d has not happened yet (now %d)", rev, now)
		}
		return ScreenResult{}, Errorf(CodeRevExpired, "rev %d is no longer kept (oldest kept %d, now %d)", rev, sv.s.Oldest(), sv.s.Rev())
	}
	st := snap.State
	res := ScreenResult{Rev: snap.Rev, Cols: st.Cols, Rows: st.Rows, Title: st.Title, Cursor: wireCursor(st.Cursor), AltScreen: st.AltScreen}
	region := Region{}
	if a.Scope == "Line" {
		region = Region{Row: st.Cursor.Row, Rows: 1}
	} else if a.Region != nil {
		region = *a.Region
	}
	if e := checkRegion(region, st.Cols, st.Rows); e != nil {
		return res, e
	}
	if region.Col > 0 || region.Cols > 0 {
		return res, Errorf(CodeBadRequest, "a past revision keeps whole rows: give region rows only, or omit rev")
	}
	end := len(st.Lines)
	if region.Rows > 0 {
		end = min(end, region.Row+region.Rows)
	}
	start := min(region.Row, end)
	res.Lines = nonNil(st.Lines[start:end])
	if a.Cells {
		res.Runs = wireRuns(st.Runs[start:end])
	}
	return res, nil
}

func (sv *Server) diff(a DiffArgs) (any, *Error) {
	cur := sv.s.Latest()
	if a.Since > cur.Rev {
		return nil, Errorf(CodeBadRequest, "rev %d has not happened yet (now %d)", a.Since, cur.Rev)
	}
	res := DiffResult{Rev: cur.Rev, Changed: map[int]string{}}
	old, ok := sv.s.Snapshot(a.Since)
	if !ok {
		for i, l := range cur.State.Lines {
			res.Changed[i] = l
		}
		res.Full = true
		return res, nil
	}
	for i, l := range cur.State.Lines {
		if i >= len(old.State.Lines) || old.State.Lines[i] != l {
			res.Changed[i] = l
		}
	}
	return res, nil
}

func (sv *Server) shot(a ShotArgs) (any, *Error) {
	var buf bytes.Buffer
	var rev uint64
	err := sv.s.View(func(r *render.Renderer, rv uint64) error {
		rev = rv
		f, e := r.Frame()
		if e != nil {
			return e
		}
		return png.Encode(&buf, f)
	})
	if err != nil {
		return nil, Errorf(CodeInternal, "%v", err)
	}
	path := a.Path
	if path != "" && !filepath.IsAbs(path) {
		return nil, Errorf(CodeBadRequest, "shot: path %q must be absolute (the server's working directory is not yours)", path)
	}
	if path == "" {
		if err := privateDir(filepath.Join(sv.dir, "shots")); err != nil {
			return nil, Errorf(CodeInternal, "%v", err)
		}
		path = filepath.Join(sv.dir, "shots", fmt.Sprintf("rev%06d-%d.png", rev, time.Now().UnixNano()))
	}
	if err := writePrivate(path, buf.Bytes()); err != nil {
		return nil, Errorf(CodeBadRequest, "shot: %v", err)
	}
	return ShotResult{Path: path}, nil
}

// input encodes and sends bytes, then lets the screen settle briefly so the
// control log records what the input produced.
// sendErr maps a failure to send input to a protocol error.
func sendErr(err error) *Error {
	if errors.Is(err, record.ErrProgramExited) || errors.Is(err, record.ErrSessionEnded) {
		return Errorf(CodeExited, "the program has exited; input was not sent")
	}
	return nil
}

func (sv *Server) input(settle *Duration, fn func(r *render.Renderer) ([]byte, error)) (any, *Error) {
	if err := sv.s.Encode(fn); err != nil {
		if e := sendErr(err); e != nil {
			return nil, e
		}
		if errors.Is(err, render.ErrMouseOff) {
			return nil, Errorf(CodeMouseOff, "mouse: the program has not enabled mouse reporting")
		}
		return nil, Errorf(CodeBadRequest, "%v", err)
	}
	sv.settle(sv.settleLimit(settle))
	return InputResult{Rev: sv.s.Rev()}, nil
}

// pause waits d between two pieces of a request's input. It fails once the
// client has left (or the server is closing), so what is left of the input
// is not sent into the next client's.
func pause(ctx context.Context, d time.Duration) *Error {
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
	if ctx.Err() != nil {
		return Errorf(CodeInternal, "the client went away or the session is ending; the rest of the input was not sent")
	}
	return nil
}

func (sv *Server) key(ctx context.Context, a KeyArgs) (any, *Error) {
	if len(a.Keys) == 0 {
		return nil, Errorf(CodeBadRequest, "key: keys is empty")
	}
	if a.Repeat < 0 {
		return nil, Errorf(CodeBadRequest, "key: repeat %d: want 1 or more", a.Repeat)
	}
	if e := notNegative("interval", &a.Interval); e != nil {
		return nil, e
	}
	// Check every key before sending any, so a refused request sends nothing.
	var bad *Error
	sv.s.View(func(r *render.Renderer, _ uint64) error {
		for _, k := range a.Keys {
			if _, err := r.Key(k); err != nil {
				bad = Errorf(CodeUnknownKey, "key %q: %v (nothing was sent)", k, err)
				return nil
			}
		}
		return nil
	})
	if bad != nil {
		return nil, bad
	}
	repeat := max(a.Repeat, 1)
	for i := 0; i < repeat; i++ {
		for _, k := range a.Keys {
			var keyErr error
			err := sv.s.Encode(func(r *render.Renderer) ([]byte, error) {
				b, e := r.Key(k)
				keyErr = e
				return b, e
			})
			if keyErr != nil {
				return nil, Errorf(CodeUnknownKey, "key %q: %v", k, keyErr)
			}
			if err != nil {
				if e := sendErr(err); e != nil {
					return nil, e
				}
				return nil, Errorf(CodeInternal, "%v", err)
			}
			if e := pause(ctx, time.Duration(a.Interval)); e != nil {
				return nil, e
			}
		}
	}
	sv.settle(sv.settleLimit(a.Settle))
	return InputResult{Rev: sv.s.Rev()}, nil
}

func (sv *Server) typeText(ctx context.Context, a TypeArgs) (any, *Error) {
	if e := notNegative("interval", &a.Interval); e != nil {
		return nil, e
	}
	if a.Interval <= 0 {
		return sv.input(a.Settle, func(r *render.Renderer) ([]byte, error) {
			var out []byte
			for _, ch := range a.Text {
				b, e := r.TypeRune(ch)
				if e != nil {
					return nil, e
				}
				out = append(out, b...)
			}
			return out, nil
		})
	}
	for _, ch := range a.Text {
		if err := sv.s.Encode(func(r *render.Renderer) ([]byte, error) { return r.TypeRune(ch) }); err != nil {
			if e := sendErr(err); e != nil {
				return nil, e
			}
			return nil, Errorf(CodeBadRequest, "%v", err)
		}
		if e := pause(ctx, time.Duration(a.Interval)); e != nil {
			return nil, e
		}
	}
	sv.settle(sv.settleLimit(a.Settle))
	return InputResult{Rev: sv.s.Rev()}, nil
}

// settle waits up to 300ms for the input to change the screen, then until the
// screen has been quiet for 50ms, at most a second in all.
// maxScrollbackCount caps the rows one scrollback request returns.
const maxScrollbackCount = 10000

func (sv *Server) scrollback(a ScrollbackArgs) (any, *Error) {
	count := 100
	if a.Count != nil {
		count = *a.Count
	}
	if count < 0 || count > maxScrollbackCount {
		return nil, Errorf(CodeBadRequest, "scrollback: count %d: want 0 to %d", count, maxScrollbackCount)
	}
	if a.From != nil && *a.From < 0 {
		return nil, Errorf(CodeBadRequest, "scrollback: from %d: want 0 (the oldest row) or more", *a.From)
	}
	var res ScrollbackResult
	err := sv.s.View(func(r *render.Renderer, _ uint64) error {
		total, err := r.ScrollbackLen()
		if err != nil {
			return err
		}
		res.Total, res.From = total, max(0, total-count)
		if a.From != nil {
			res.From = *a.From
		}
		lines, runs, err := r.Scrollback(res.From, count)
		res.Lines = nonNil(lines)
		if a.Cells {
			res.Runs = wireRuns(runs)
		}
		return err
	})
	if err != nil {
		return nil, Errorf(CodeInternal, "scrollback: %v", err)
	}
	return res, nil
}

func (sv *Server) resize(a ResizeArgs) (any, *Error) {
	if a.Cols < 1 || a.Rows < 1 {
		return nil, Errorf(CodeBadRequest, "resize: cols and rows are required, each at least 1")
	}
	if err := sv.s.Resize(a.Cols, a.Rows); err != nil {
		if e := sendErr(err); e != nil {
			return nil, e
		}
		return nil, Errorf(CodeBadRequest, "resize to %dx%d: %v", a.Cols, a.Rows, err)
	}
	sv.settle(sv.settleLimit(a.Settle)) // let the program redraw for its new size
	return InputResult{Rev: sv.s.Rev()}, nil
}

// defaultSettle is how long input ops wait at most for the screen to settle.
const defaultSettle = time.Second

// settleLimit is a request's settle limit, or the session's.
func (sv *Server) settleLimit(req *Duration) time.Duration {
	switch {
	case req != nil:
		return time.Duration(*req)
	case sv.opt.Settle != nil:
		return *sv.opt.Settle
	}
	return defaultSettle
}

// settle waits, at most limit, for the screen to stop changing: 300ms with no
// change at first, then 50ms after the last change.
func (sv *Server) settle(limit time.Duration) {
	if limit <= 0 {
		return
	}
	ch, unsub := sv.s.Subscribe()
	defer unsub()
	stop := time.NewTimer(limit)
	defer stop.Stop()
	quiet := time.NewTimer(min(300*time.Millisecond, limit))
	defer quiet.Stop()
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
			quiet.Reset(50 * time.Millisecond)
		case <-quiet.C:
			return
		case <-stop.C:
			return
		case <-sv.s.Done():
			return
		}
	}
}

func (sv *Server) export(a ExportArgs) (any, *Error) {
	if a.Format != "" && a.Format != "tape" {
		return nil, Errorf(CodeBadRequest, "export: format %q: only tape is supported", a.Format)
	}
	if a.Path == "" {
		return nil, Errorf(CodeBadRequest, "export: path is required")
	}
	if !filepath.IsAbs(a.Path) {
		return nil, Errorf(CodeBadRequest, "export: path %q must be absolute (the server's working directory is not yours)", a.Path)
	}
	if sv.s.Interactive() {
		return nil, Errorf(CodeBadRequest, "export: a person drove this session, and their input is in session.cast, not in the control log a tape is made from")
	}
	// Build the whole tape before touching the destination.
	var tape bytes.Buffer
	if err := ExportTape(sv.dir, &tape); err != nil {
		return nil, Errorf(CodeInternal, "%v", err)
	}
	if err := writePrivate(a.Path, tape.Bytes()); err != nil {
		return nil, Errorf(CodeBadRequest, "export: %v", err)
	}
	return ExportResult{Path: a.Path}, nil
}

var signals = map[string]syscall.Signal{"": 0, "HUP": 0, "INT": syscall.SIGINT, "TERM": syscall.SIGTERM, "KILL": syscall.SIGKILL}

func (sv *Server) stopProgram(a StopArgs) (any, *Error) {
	name := strings.TrimPrefix(strings.ToUpper(a.Signal), "SIG")
	sig, ok := signals[name]
	if !ok {
		return nil, Errorf(CodeBadRequest, "stop: signal %q: want HUP, INT, TERM or KILL", a.Signal)
	}
	err := sv.s.Stop(sig)
	exit, ended := ExitStatus(sv.s.ExitErr())
	res := StopResult{Exit: &exit, Signal: ended}
	if sv.s.EndedByStop() {
		// The program died of the stop that was asked for: not an error.
		res.Stopped = true
		res.Signal = name
		if res.Signal == "" {
			res.Signal = "HUP"
		}
		err = sv.s.FinishErr()
	}
	if err != nil {
		res.Error = err.Error()
	}
	return res, nil
}
