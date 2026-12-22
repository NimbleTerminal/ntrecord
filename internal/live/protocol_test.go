package live

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// raw sends one line and returns the answer as sent.
func (c *client) raw(line string) map[string]any {
	c.t.Helper()
	go fmt.Fprintln(c.conn, line)
	c.conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	b, err := c.rd.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("no answer to %.80s: %v", line, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		c.t.Fatal(err)
	}
	return m
}

func code(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

// An events request is answered before any event, so a client knows it is
// subscribed even when the screen is idle.
func TestEventsAreAcknowledged(t *testing.T) {
	h := startServer(t, `printf hi; sleep 30`, false)
	h.dial().ok("wait", map[string]any{"text": "hi"})
	h.dial().ok("wait", map[string]any{"stable": "200ms"})
	rev := h.s.Rev()
	m := h.dial().raw(fmt.Sprintf(`{"id":"e","op":"events","since":%d}`, rev))
	res, _ := m["result"].(map[string]any)
	if m["id"] != "e" || m["ok"] != true || res["rev"] != float64(rev) {
		t.Fatalf("answer = %v", m)
	}
}

func TestBadValuesAreRefused(t *testing.T) {
	h := startServer(t, `printf hi; cat`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "hi"})
	for _, line := range []string{
		`{"op":"screen","scope":"line"}`,
		`{"op":"screen","scope":"line","rev":0}`,
		`{"op":"screen","scope":"Line","region":{"row":0,"col":0}}`,
		`{"op":"wait","text":"hi","scope":"line"}`,
		`{"op":"wait","stable":"10ms","region":{"row":0,"col":0}}`,
		`{"op":"wait","stable":"10ms","scope":"Line"}`,
		`{"op":"wait","stable":"10ms","after":0}`,
		`{"op":"wait","text":"hi","after":99999}`,
		`{"op":"wait","text":"hi","timeout":"-1s"}`,
		`{"op":"wait","text":"hi","stable":"-1s"}`,
		`{"op":"key","keys":["a"],"repeat":-1}`,
		`{"op":"key","keys":["a"],"interval":"-1s"}`,
		`{"op":"type","text":"a","interval":"-1s"}`,
		`{"op":"type","text":"a","settle":"-1s"}`,
	} {
		if m := c.raw(line); code(m) != CodeBadRequest {
			t.Errorf("%s = %v, want bad_request", line, m)
		} else if _, has := m["result"]; has {
			t.Errorf("%s: a refusal carries a result: %v", line, m)
		}
	}
}

// timeout "0s" looks once, as settle "0s" does not wait.
func TestWaitTimeoutZeroLooksOnce(t *testing.T) {
	h := startServer(t, `printf hi; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "hi"})
	c.ok("wait", map[string]any{"text": "hi", "timeout": "0s"})
	start := time.Now()
	if r := c.call("wait", map[string]any{"text": "never", "timeout": "0s"}); r.OK || r.Error.Code != CodeTimeout {
		t.Fatalf("wait = %+v", r)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
}

// after keeps a wait from matching what was on the screen before a key.
func TestWaitAfterIgnoresTheOldScreen(t *testing.T) {
	h := startServer(t, `stty -echo; printf ready; read x; sleep 0.8; printf '\033[2J\033[Hbusy'; sleep 0.3; printf '\033[2J\033[Hready again'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "ready"})
	in := c.ok("key", map[string]any{"keys": []string{"Enter"}, "settle": "0s"})
	before, ok := in["before"].(float64)
	if !ok {
		t.Fatalf("key = %v, want the revision before it", in)
	}
	res := c.ok("wait", map[string]any{"text": "ready", "after": before, "timeout": "10s"})
	if res["rev"].(float64) <= before {
		t.Fatalf("wait after %v matched rev %v", before, res["rev"])
	}
	if s := strings.Join(h.s.Latest().State.Lines, ""); !strings.Contains(s, "ready again") {
		t.Fatalf("matched the screen from before the key: %q", s)
	}
}

func TestStatusProgress(t *testing.T) {
	h := startServer(t, `printf '\033]7501;id=a:state=working:progress=0\033\\\033]7501;id=b:state=working\033\\hi'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "hi"})
	got := map[string]any{}
	for _, s := range c.ok("status", nil)["statuses"].([]any) {
		m := s.(map[string]any)
		id, _ := m["id"].(string)
		if p, has := m["progress"]; has {
			got[id] = p
		} else {
			got[id] = "absent"
		}
	}
	if got["a"] != float64(0) || got["b"] != "absent" {
		t.Fatalf("progress = %v, want 0 and absent", got)
	}
}

func TestRequestWithoutAnOpKeepsItsID(t *testing.T) {
	h := startServer(t, `cat`, false)
	if m := h.dial().raw(`{"id":7}`); m["id"] != float64(7) || code(m) != CodeBadRequest {
		t.Fatalf("answer = %v", m)
	}
}

func TestOversizeRequestIsAnswered(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := h.dial()
	if m := c.raw(`{"op":"paste","text":"` + strings.Repeat("a", 5<<20) + `"}`); code(m) != CodeBadRequest {
		t.Fatalf("answer = %v", m)
	}
	c.ok("hello", nil) // the connection goes on
}

func TestDiffPastHistoryIsTheWholeScreen(t *testing.T) {
	h := startServer(t, `i=0; while [ $i -lt 400 ]; do printf "\rn$i"; i=$((i+1)); sleep 0.002; done; printf ' end'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "end", "timeout": "20s"})
	if h.s.Oldest() == 0 {
		t.Skip("history not exceeded")
	}
	d := c.ok("diff", map[string]any{"since": 0})
	if d["full"] != true || len(d["changed"].(map[string]any)) != 8 {
		t.Fatalf("diff = %v", d)
	}
}

func TestDeathBySignalIsNamed(t *testing.T) {
	h := startServer(t, `kill -KILL $$`, false)
	c := h.dial()
	res := c.ok("wait", map[string]any{"exit": true})
	if res["exit"] != float64(137) || res["signal"] != "KILL" {
		t.Fatalf("wait = %v", res)
	}
	c.raw(`{"op":"events"}`)
	for {
		b, err := c.rd.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var e map[string]any
		json.Unmarshal(b, &e)
		if e["event"] == "exit" {
			if e["exit"] != float64(137) || e["signal"] != "KILL" {
				t.Fatalf("event = %v", e)
			}
			return
		}
	}
}

func TestHelloNamesTheVersion(t *testing.T) {
	h := startServerWith(t, `cat`, false, ServerOptions{Version: "v9.9.9"})
	if m := h.dial().ok("hello", nil); m["ntrecord"] != "v9.9.9" {
		t.Fatalf("hello = %v", m)
	}
}

// A run has one shape: a keyframe's is a screen's.
func TestKeyframeRunsMatchTheScreens(t *testing.T) {
	h := startServer(t, `printf '\033[1;31mred\033[0m plain'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "plain"})
	want, _ := json.Marshal(c.ok("screen", map[string]any{"cells": true})["runs"])
	data, err := os.ReadFile(filepath.Clean(c.ok("keyframe", nil)["path"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	var kf map[string]any
	json.Unmarshal(data, &kf)
	if got, _ := json.Marshal(kf["runs"]); string(got) != string(want) {
		t.Fatalf("keyframe runs = %.300s\nscreen runs   = %.300s", got, want)
	}
}

// Something else changing does not make old text new: only a match on a row
// that changed after the revision counts.
func TestWaitAfterIgnoresOldTextOnANewScreen(t *testing.T) {
	h := startServer(t, `stty -echo; printf 'ready\r\n'; read x; printf 'spinner'; sleep 0.8; printf '\033[2J\033[Hbusy'; sleep 0.3; printf '\033[2J\033[Hready\r\n'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "ready"})
	before := c.ok("key", map[string]any{"keys": []string{"Enter"}})["before"]
	c.ok("wait", map[string]any{"text": "spinner", "after": before})
	res := c.ok("wait", map[string]any{"text": "ready", "after": before, "timeout": "10s"})
	snap, _ := h.s.Snapshot(uint64(res["rev"].(float64)))
	if s := strings.Join(snap.State.Lines, "\n"); strings.Contains(s, "spinner") {
		t.Fatalf("matched text from before the key: %q", s)
	}
	// By now ready has gone and come back, so it is new to any later wait too.
	c.ok("wait", map[string]any{"text": "ready", "after": before, "timeout": "0s"})
	if r := c.call("wait", map[string]any{"text": "ready", "after": res["rev"], "timeout": "0s"}); r.OK {
		t.Fatalf("nothing changed since, but it matched: %+v", r.Result)
	}
}

func TestWaitStatusAfter(t *testing.T) {
	h := startServer(t, `stty -echo; printf '\033]7501;state=done\033\\ready'; read x; printf ' go'; sleep 0.6; printf '\033]7501;state=working\033\\'; sleep 0.3; printf '\033]7501;state=done\033\\ end'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "ready"})
	before := c.ok("key", map[string]any{"keys": []string{"Enter"}})["before"]
	c.ok("wait", map[string]any{"text": "go", "after": before})
	c.ok("wait", map[string]any{"status": map[string]any{"state": "done"}, "after": before, "timeout": "10s"})
	if s := strings.Join(h.s.Latest().State.Lines, ""); !strings.Contains(s, "end") {
		t.Fatalf("matched the status from before the key: %q", s)
	}
}
