package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nimbleterminal.dev/ntrecord/live"
)

// settleOps take --settle D: the longest to wait for the screen to settle.
var settleOps = map[string]bool{"key": true, "type": true, "paste": true, "mouse": true, "resize": true}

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
  (key, type, paste, mouse and resize take --settle D: the longest to wait
  for the screen to settle before answering; 0s answers at once)
  wait --text REGEXP [--line] [--region R,C,ROWS,COLS] [--timeout D]
  wait --stable D [--timeout D]
  wait --status state=S,app=A,id=I,kind=K [--timeout D]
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

// splitArgs separates --flags (with values, unless boolean) from positionals,
// in any order.
func splitArgs(args []string, bools map[string]bool) (map[string]string, []string, error) {
	flags := map[string]string{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") || a == "--" {
			pos = append(pos, a)
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		if bools[name] {
			flags[name] = "true"
			continue
		}
		if !hasVal {
			if i+1 >= len(args) {
				return nil, nil, usageErr("--%s needs a value", name)
			}
			i++
			val = args[i]
		}
		flags[name] = val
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
	bools := map[string]bool{"cells": true, "line": true, "exit": true, "frames": true}
	flags, pos, err := splitArgs(args, bools)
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
	if v, ok := flags["settle"]; ok && settleOps[op] {
		m["settle"] = v
	}
	return m, nil
}

// infoWait is how long ctl --info waits for a session that is starting.
const infoWait = 10 * time.Second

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
		ev, err := c.Events(ctx, a)
		if err != nil {
			return ctlError(err)
		}
		defer ev.Close()
		enc := json.NewEncoder(stdout)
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
	err = c.Call(ctx, op, req, &result)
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
			fmt.Fprintf(stdout, "%s\n", b)
		}
	} else if err == nil {
		printResult(stdout, op, result)
	}
	return ctlError(err)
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
			fmt.Fprintf(w, "exited %v\n", m["exit"])
		} else {
			fmt.Fprintf(w, "rev %v\n", m["rev"])
		}
	default:
		fmt.Fprintln(w, string(raw))
	}
}
