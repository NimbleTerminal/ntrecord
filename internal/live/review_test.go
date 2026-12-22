package live

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readEvents reads stream lines until n events arrive or the stream ends.
func readEvents(t *testing.T, c *client, n int) []map[string]any {
	t.Helper()
	var out []map[string]any
	c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for len(out) < n {
		line, err := c.rd.ReadBytes('\n')
		if err != nil {
			break
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func startEvents(t *testing.T, h *harness, args map[string]any) *client {
	t.Helper()
	c := h.dial()
	m := map[string]any{"id": 1, "op": "events"}
	for k, v := range args {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	c.conn.Write(append(b, '\n'))
	c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := c.rd.ReadBytes('\n') // the answer; events follow
	if err != nil {
		t.Fatal(err)
	}
	if bytes := string(line); !strings.Contains(bytes, `"ok":true`) {
		c.rd = bufio.NewReader(io.MultiReader(strings.NewReader(bytes), c.rd))
	}
	return c
}

func revOf(m map[string]any) uint64 { f, _ := m["rev"].(float64); return uint64(f) }

func TestStopRespondsWhenServerExitsWithProgram(t *testing.T) {
	for i := 0; i < 3; i++ {
		h := startServerWith(t, `sleep 30`, false, ServerOptions{ExitWithProgram: true})
		r := h.dial().call("stop", nil)
		if !r.OK {
			t.Fatalf("stop: %+v", r.Error)
		}
	}
}

func TestScreenAtRev(t *testing.T) {
	h := startServer(t, `echo first; sleep 0.5; echo second; sleep 30`, false)
	c := h.dial()
	r1 := c.ok("wait", map[string]any{"text": "first", "timeout": "5s"})["rev"]
	c.ok("wait", map[string]any{"text": "second", "timeout": "5s"})
	old := c.ok("screen", map[string]any{"rev": r1, "cells": true})
	if got := lines(old); !strings.Contains(got, "first") || strings.Contains(got, "second") {
		t.Fatalf("screen at rev %v:\n%s", r1, got)
	}
	if old["rev"] != r1 || old["runs"] == nil {
		t.Fatalf("screen at rev: %+v", old)
	}
	if r := c.call("screen", map[string]any{"rev": 9999}); r.OK || r.Error.Code != CodeBadRequest {
		t.Fatalf("future rev: %+v", r)
	}
}

func TestDiffAnyRecentRev(t *testing.T) {
	h := startServer(t, `i=0; while [ $i -lt 40 ]; do echo l$i; i=$((i+1)); sleep 0.005; done; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "l39", "timeout": "10s"})
	cur := uint64(c.ok("screen", nil)["rev"].(float64))
	for r := uint64(0); r < cur; r++ {
		if res := c.call("diff", map[string]any{"since": r}); !res.OK {
			t.Fatalf("diff since %d (now %d): %+v", r, cur, res.Error)
		}
	}
}

func TestRegionOutsideScreen(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	r := h.dial().call("screen", map[string]any{"region": map[string]any{"row": 100, "col": 0, "rows": 1, "cols": 1}})
	if r.OK || r.Error.Code != CodeBadRequest {
		t.Fatalf("region outside the screen: %+v", r)
	}
}

func TestScreenLineWithCells(t *testing.T) {
	h := startServer(t, `printf '\033[1mbold'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "bold", "timeout": "5s"})
	m := c.ok("screen", map[string]any{"scope": "Line", "cells": true})
	if runs, _ := m["runs"].([]any); len(runs) != 1 {
		t.Fatalf("line scope with cells: runs = %v", m["runs"])
	}
}

func TestEventsAfterExit(t *testing.T) {
	h := startServer(t, `exit 3`, false)
	h.dial().ok("wait", map[string]any{"exit": true, "timeout": "5s"})
	evs := readEvents(t, startEvents(t, h, nil), 10)
	if len(evs) == 0 || evs[len(evs)-1]["event"] != "exit" || evs[len(evs)-1]["exit"] != 3.0 {
		t.Fatalf("events after exit: %v", evs)
	}
}

func TestEventsFrames(t *testing.T) {
	h := startServer(t, `cat`, false)
	ev := startEvents(t, h, map[string]any{"frames": true})
	h.dial().ok("type", map[string]any{"text": "hello"})
	for _, e := range readEvents(t, ev, 10) {
		if e["event"] == "rev" && strings.Contains(strings.Join(toStrings(e["lines"]), "\n"), "hello") {
			return
		}
	}
	t.Fatal("no rev event carried the frame with hello")
}

// A client that saw rev N asks for everything after it and gets each
// revision, in order, from history.
func TestEventsSinceReplays(t *testing.T) {
	h := startServer(t, `i=0; while [ $i -lt 10 ]; do echo l$i; i=$((i+1)); sleep 0.02; done; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "l9", "timeout": "5s"})
	cur := uint64(c.ok("screen", nil)["rev"].(float64))
	evs := readEvents(t, startEvents(t, h, map[string]any{"since": 1, "frames": true}), int(cur-1))
	for i, e := range evs {
		if e["event"] != "rev" || revOf(e) != uint64(i+2) || e["lines"] == nil {
			t.Fatalf("event %d: %v", i, e)
		}
	}
	if len(evs) != int(cur-1) {
		t.Fatalf("got %d events, want revs 2..%d", len(evs), cur)
	}
}

func TestExportRefusedKeepsDestination(t *testing.T) {
	h := startServer(t, `sleep 30`, true)
	os.WriteFile(filepath.Join(h.dir, "session.json"), []byte(`{"program":["/bin/sh"],"cols":40,"rows":8}`), 0o600)
	dst := filepath.Join(t.TempDir(), "keep.tape")
	os.WriteFile(dst, []byte("precious"), 0o600)
	if r := h.dial().call("export", map[string]any{"format": "tape", "path": dst}); r.OK || r.Error.Code != CodeBadRequest {
		t.Fatalf("export of an interactive session: %+v", r)
	}
	if b, _ := os.ReadFile(dst); string(b) != "precious" {
		t.Fatalf("destination truncated: %q", b)
	}
}

func TestArtifactsPrivate(t *testing.T) {
	h := startServer(t, `echo hi; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "hi", "timeout": "5s"})
	c.ok("shot", nil)
	c.ok("keyframe", nil)
	os.WriteFile(filepath.Join(h.dir, "session.json"), []byte(`{"program":["/bin/sh"],"cols":40,"rows":8}`), 0o600)
	out := filepath.Join(t.TempDir(), "x.tape")
	c.ok("export", map[string]any{"format": "tape", "path": out})
	check := func(p string, d fs.DirEntry) {
		fi, _ := os.Stat(p)
		want := os.FileMode(0o600)
		if d.IsDir() {
			want = 0o700
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s: %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
	filepath.WalkDir(h.dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && p != h.dir {
			check(p, d)
		}
		return nil
	})
	fi, _ := os.Stat(out)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("export: %v", fi.Mode().Perm())
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}
