package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"nimbleterminal.dev/ntrecord/live"
)

const ctlUsage = `Usage: ntrecord ctl [--socket PATH | --info PATH] [--json] <op> [args]

Drives a session started with ntrecord live. --socket defaults to
$NTRECORD_LIVE_SOCKET; --info waits up to 10s for a session that is
starting. Exit status: 0 ok, 1 the request failed, 2 bad invocation, 3 a
wait timed out.

  hello
  screen [--rev N] [--cells] [--line] [--region ROW,COL,ROWS,COLS]
  diff SINCE
  shot [PATH]
  images
  status
  key KEY... [--repeat N] [--interval D]      e.g. key Down Down Enter, key Ctrl+C
  type TEXT [--interval D]
  paste TEXT
  mouse ACTION ROW COL [--button N] [--delta N]   click, down, up, move, scroll
  (text that starts with dashes goes after --: type -- '--help')
  (key, type, paste, mouse and resize take --settle D: the longest to wait
  for the screen to settle before answering; 0s answers at once)
  wait --text REGEXP [--line] [--region R,C,ROWS,COLS] [--after REV] [--timeout D]
      (--after REV: match only text that appeared after REV, not old text that
      scrolled; give the "before" that key and the other input ops answer with)
  wait --stable D [--timeout D]
  wait --status state=S,app=A,id=I,kind=K [--after REV] [--timeout D]
  wait --exit [--timeout D]
  keyframe
  mark NOTE
  resize COLS ROWS
  scrollback [--from N] [--count N] [--cells]
  events [--since REV] [--frames] [--cells]
  export tape PATH
  stop [--signal HUP|INT|TERM|KILL]`

// codedError carries a process exit status other than 1.
type codedError struct {
	code int
	err  error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

func usageErr(format string, a ...any) error {
	return &codedError{code: 2, err: fmt.Errorf("ctl: "+format+" (see ntrecord ctl --help)", a...)}
}

// opSpec is what an op takes on ctl's command line. Anything else is refused:
// a misspelled flag that is ignored looks like one that had no effect.
type opSpec struct {
	flags string // with a value
	bools string
	args  int // the most positional arguments; -1 is any number
}

var opSpecs = map[string]opSpec{
	"hello":      {},
	"screen":     {flags: "rev region", bools: "cells line"},
	"diff":       {args: 1},
	"shot":       {args: 1},
	"images":     {},
	"status":     {},
	"key":        {flags: "repeat interval settle", args: -1},
	"type":       {flags: "interval settle", args: -1},
	"paste":      {flags: "settle", args: -1},
	"mouse":      {flags: "button delta settle", args: 3},
	"wait":       {flags: "text region after stable status timeout", bools: "line exit"},
	"keyframe":   {},
	"mark":       {args: -1},
	"resize":     {flags: "settle", args: 2},
	"scrollback": {flags: "from count", bools: "cells"},
	"events":     {flags: "since", bools: "frames cells"},
	"export":     {args: 2},
	"stop":       {flags: "signal"},
}

// splitArgs separates --flags (with values, unless boolean) from positionals,
// in any order. After "--" everything is positional, so text may start with
// dashes.
func splitArgs(op string, args []string) (map[string]string, []string, error) {
	spec, ok := opSpecs[op]
	if !ok {
		return nil, nil, usageErr("unknown op %q", op)
	}
	values, bools := strings.Fields(spec.flags), strings.Fields(spec.bools)
	flags := map[string]string{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "--") {
			pos = append(pos, a)
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		switch {
		case slices.Contains(bools, name):
			if hasVal && val != "true" && val != "false" {
				return nil, nil, usageErr("--%s takes no value", name)
			}
			if !hasVal {
				val = "true"
			}
		case slices.Contains(values, name):
			if !hasVal {
				if i+1 >= len(args) {
					return nil, nil, usageErr("--%s needs a value", name)
				}
				i++
				val = args[i]
			}
		case name == "json" || name == "socket" || name == "info":
			return nil, nil, usageErr("--%s goes before the op: ntrecord ctl --%s … %s", name, name, op)
		case op == "type" || op == "paste" || op == "mark":
			return nil, nil, usageErr("%s has no flag --%s; text that starts with dashes goes after --: %s -- '%s'", op, name, op, a)
		default:
			return nil, nil, usageErr("%s has no flag --%s", op, name)
		}
		flags[name] = val
	}
	if spec.args >= 0 && len(pos) > spec.args {
		return nil, nil, usageErr("%s: unexpected argument %q", op, pos[spec.args])
	}
	return flags, pos, nil
}

func parseRegion(s string) (*live.Region, error) {
	parts := strings.Split(s, ",")
	if len(parts) < 2 || len(parts) > 4 {
		return nil, usageErr("--region wants ROW,COL[,ROWS[,COLS]]")
	}
	var n [4]int
	for i, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return nil, usageErr("--region: %v", err)
		}
		n[i] = v
	}
	return &live.Region{Row: n[0], Col: n[1], Rows: n[2], Cols: n[3]}, nil
}

// buildRequest turns `op args...` into a request object.
func buildRequest(op string, args []string) (map[string]any, error) {
	flags, pos, err := splitArgs(op, args)
	if err != nil {
		return nil, err
	}
	m := map[string]any{"op": op}
	need := func(n int, what string) error {
		if len(pos) < n {
			return usageErr("%s needs %s", op, what)
		}
		return nil
	}
	atoi := func(s string) (int, error) {
		v, err := strconv.Atoi(s)
		if err != nil {
			return 0, usageErr("%s: %v", op, err)
		}
		return v, nil
	}
	if v, ok := flags["timeout"]; ok {
		m["timeout"] = v
	}
	if v, ok := flags["interval"]; ok {
		m["interval"] = v
	}
	switch op {
	case "hello", "images", "status", "keyframe":
	case "screen":
		if flags["cells"] == "true" {
			m["cells"] = true
		}
		if v, ok := flags["rev"]; ok {
			n, err := atoi(v)
			if err != nil {
				return nil, err
			}
			m["rev"] = n
		}
		if flags["line"] == "true" {
			m["scope"] = "Line"
		}
		if v, ok := flags["region"]; ok {
			r, err := parseRegion(v)
			if err != nil {
				return nil, err
			}
			m["region"] = r
		}
	case "diff":
		if err := need(1, "a revision"); err != nil {
			return nil, err
		}
		n, err := atoi(pos[0])
		if err != nil {
			return nil, err
		}
		m["since"] = n
	case "shot":
		if len(pos) > 0 {
			p, err := filepath.Abs(pos[0]) // relative to this shell, not to the server
			if err != nil {
				return nil, usageErr("shot: %v", err)
			}
			m["path"] = p
		}
	case "key":
		if err := need(1, "at least one key"); err != nil {
			return nil, err
		}
		m["keys"] = pos
		if v, ok := flags["repeat"]; ok {
			n, err := atoi(v)
			if err != nil {
				return nil, err
			}
			m["repeat"] = n
		}
	case "type", "paste":
		if err := need(1, "text"); err != nil {
			return nil, err
		}
		m["text"] = strings.Join(pos, " ")
	case "mouse":
		if err := need(3, "ACTION ROW COL"); err != nil {
			return nil, err
		}
		row, err := atoi(pos[1])
		if err != nil {
			return nil, err
		}
		col, err := atoi(pos[2])
		if err != nil {
			return nil, err
		}
		m["action"], m["row"], m["col"] = pos[0], row, col
		for _, k := range []string{"button", "delta"} {
			if v, ok := flags[k]; ok {
				n, err := atoi(v)
				if err != nil {
					return nil, err
				}
				m[k] = n
			}
		}
	case "wait":
		if v, ok := flags["text"]; ok {
			m["text"] = v
		}
		if v, ok := flags["after"]; ok {
			n, err := atoi(v)
			if err != nil {
				return nil, err
			}
			m["after"] = n
		}
		if v, ok := flags["stable"]; ok {
			m["stable"] = v
		}
		if flags["exit"] == "true" {
			m["exit"] = true
		}
		if flags["line"] == "true" {
			m["scope"] = "Line"
		}
		if v, ok := flags["region"]; ok {
			r, err := parseRegion(v)
			if err != nil {
				return nil, err
			}
			m["region"] = r
		}
		if v, ok := flags["status"]; ok {
			st := map[string]string{}
			for _, kv := range strings.Split(v, ",") {
				k, val, _ := strings.Cut(kv, "=")
				st[strings.TrimSpace(k)] = strings.TrimSpace(val)
			}
			m["status"] = st
		}
	case "scrollback":
		if flags["cells"] == "true" {
			m["cells"] = true
		}
		for _, f := range []string{"from", "count"} {
			if v, ok := flags[f]; ok {
				n, err := atoi(v)
				if err != nil {
					return nil, err
				}
				m[f] = n
			}
		}
	case "resize":
		if err := need(2, "columns and rows (resize COLS ROWS)"); err != nil {
			return nil, err
		}
		cols, err := atoi(pos[0])
		if err != nil {
			return nil, err
		}
		rows, err := atoi(pos[1])
		if err != nil {
			return nil, err
		}
		m["cols"], m["rows"] = cols, rows
	case "mark":
		if err := need(1, "a note"); err != nil {
			return nil, err
		}
		m["note"] = strings.Join(pos, " ")
	case "events":
		if v, ok := flags["since"]; ok {
			n, err := atoi(v)
			if err != nil {
				return nil, err
			}
			m["since"] = n
		}
		for _, f := range []string{"frames", "cells"} {
			if flags[f] == "true" {
				m[f] = true
			}
		}
	case "export":
		if err := need(2, "a format and a path (export tape PATH)"); err != nil {
			return nil, err
		}
		p, err := filepath.Abs(pos[1]) // relative to this shell, not to the server
		if err != nil {
			return nil, usageErr("export: %v", err)
		}
		m["format"], m["path"] = pos[0], p
	case "stop":
		if v, ok := flags["signal"]; ok {
			m["signal"] = v
		}
	default:
		return nil, usageErr("unknown op %q", op)
	}
	if v, ok := flags["settle"]; ok {
		m["settle"] = v
	}
	return m, nil
}

// infoWait is how long ctl --info waits for a session that is starting.
const infoWait = 10 * time.Second

// ctlAnswer is how long ctl waits for an answer, on top of the time the
// request itself takes. A socket that takes connections but never answers is
// not an ntrecord session's, or its server is stuck. (tests shorten it)
var ctlAnswer = 30 * time.Second

// requestTime is how long a request may take by its own arguments: a wait's
// timeout, or input spread out by an interval.
func requestTime(req map[string]any) time.Duration {
	dur := func(name string) time.Duration {
		v, _ := req[name].(string)
		d, _ := time.ParseDuration(v) // the server refuses a bad one
		return max(d, 0)
	}
	n := 0
	switch req["op"] {
	case "wait":
		if _, ok := req["timeout"]; !ok {
			return 30 * time.Second // the server's default
		}
		return dur("timeout")
	case "type":
		text, _ := req["text"].(string)
		n = len(text)
	case "key":
		keys, _ := req["keys"].([]string)
		repeat, _ := req["repeat"].(int)
		n = len(keys) * max(repeat, 1)
	}
	return time.Duration(n)*dur("interval") + dur("settle")
}

func ctlCommand(args []string, stdout, stderr io.Writer) error {
	socket := os.Getenv("NTRECORD_LIVE_SOCKET")
	info := ""
	asJSON := false
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch a := args[0]; {
		case a == "-h" || a == "--help":
			fmt.Fprintln(stdout, ctlUsage)
			return nil
		case a == "--json":
			asJSON = true
			args = args[1:]
		case a == "--socket" || a == "--info":
			if len(args) < 2 {
				return usageErr("%s needs a path", a)
			}
			if a == "--socket" {
				socket, info = args[1], ""
			} else {
				info = args[1]
			}
			args = args[2:]
		default:
			return usageErr("unknown option %s", a)
		}
	}
	if len(args) == 0 {
		return usageErr("give an op")
	}
	if socket == "" && info == "" {
		return usageErr("no socket: use --socket, --info or $NTRECORD_LIVE_SOCKET")
	}
	op := args[0]
	req, err := buildRequest(op, args[1:])
	if err != nil {
		return err
	}
	ctx := context.Background()
	var c *live.Client
	if info != "" {
		// A session started a moment ago may not have written its file yet.
		wctx, cancel := context.WithTimeout(ctx, infoWait)
		c, err = live.DialInfo(wctx, info)
		cancel()
		if err != nil {
			return &codedError{code: 2, err: fmt.Errorf("ctl: %w", err)}
		}
	} else if c, err = live.Dial(ctx, socket); err != nil {
		return fmt.Errorf("ctl: %w", err)
	}
	defer c.Close()
	if op == "events" {
		var a live.EventsArgs
		b, _ := json.Marshal(req)
		json.Unmarshal(b, &a)
		ectx, cancel := context.WithCancel(ctx)
		defer cancel()
		late := time.AfterFunc(ctlAnswer, cancel)
		ev, err := c.Events(ectx, a)
		if !late.Stop() {
			return noAnswer(op, socket, info, ctlAnswer)
		}
		if err != nil {
			return ctlError(err)
		}
		defer ev.Close()
		enc := json.NewEncoder(jsonWriter{stdout})
		enc.SetEscapeHTML(false)
		for {
			e, err := ev.Next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return fmt.Errorf("ctl: %w", err)
			}
			if err := enc.Encode(e); err != nil {
				return err
			}
		}
	}
	var result json.RawMessage
	limit := ctlAnswer + requestTime(req)
	cctx, cancel := context.WithTimeout(ctx, limit)
	err = c.Call(cctx, op, req, &result)
	cancel()
	if errors.Is(err, context.DeadlineExceeded) {
		return noAnswer(op, socket, info, limit)
	}
	if asJSON {
		// One request on a fresh connection: its id is 1.
		resp := map[string]any{"id": 1, "ok": err == nil}
		var e *live.Error
		if errors.As(err, &e) {
			resp["error"] = e
		} else if err == nil && len(result) > 0 {
			resp["result"] = result
		}
		if errors.As(err, &e) || err == nil {
			b, _ := json.Marshal(resp)
			fmt.Fprintf(jsonWriter{stdout}, "%s\n", b)
		}
	} else if err == nil {
		printResult(stdout, op, result)
		if op == "screen" {
			noteImages(stderr, result)
		}
	}
	return ctlError(err)
}

func noAnswer(op, socket, info string, after time.Duration) error {
	if info != "" {
		socket = info
	}
	return fmt.Errorf("ctl: %s: no answer from %s after %v: is it an ntrecord live session?", op, socket, after)
}

// ctlError turns a failed call into ctl's exit status.
func ctlError(err error) error {
	var e *live.Error
	if errors.As(err, &e) {
		return responseError(e)
	}
	if err != nil {
		return fmt.Errorf("ctl: %w", err)
	}
	return nil
}

// responseError turns a refused request into ctl's exit status.
func responseError(e *live.Error) error {
	if e == nil {
		return errors.New("ctl: refused without a reason")
	}
	err := fmt.Errorf("%s: %s", e.Code, e.Message)
	switch e.Code {
	case live.CodeTimeout:
		return &codedError{code: 3, err: err}
	case live.CodeBadRequest:
		return &codedError{code: 2, err: err}
	}
	return err
}

// noteImages says that a screen just printed as text also shows images: an app
// that draws itself as one otherwise looks blank.
func noteImages(w io.Writer, screen json.RawMessage) {
	var res live.ScreenResult
	json.Unmarshal(screen, &res)
	if note := live.ImagesNote(res.Images); note != "" {
		fmt.Fprintln(w, note)
	}
}

// printResult shows a result for a person: the screen as text, paths as
// paths, and anything else as compact JSON.
func printResult(w io.Writer, op string, raw json.RawMessage) {
	var m map[string]any
	json.Unmarshal(raw, &m)
	switch op {
	case "screen", "scrollback":
		var lines []string
		raw, _ := m["lines"].([]any)
		for _, l := range raw {
			s, _ := l.(string)
			lines = append(lines, s)
		}
		fmt.Fprintln(w, strings.TrimRight(strings.Join(lines, "\n"), "\n"))
	case "shot", "keyframe":
		fmt.Fprintln(w, m["path"])
	case "wait":
		if m["matched"] != nil {
			fmt.Fprintf(w, "matched %q at rev %v\n", m["matched"], m["rev"])
		} else if m["exit"] != nil {
			fmt.Fprintf(w, "exited %v", m["exit"])
			if m["signal"] != nil {
				fmt.Fprintf(w, " (signal %v)", m["signal"])
			}
			fmt.Fprintln(w)
		} else {
			fmt.Fprintf(w, "rev %v\n", m["rev"])
		}
	default:
		fmt.Fprintln(jsonWriter{w}, string(raw))
	}
}
