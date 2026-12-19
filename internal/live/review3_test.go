package live

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFailedKeySendsNothing(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := h.dial()
	if r := c.call("key", map[string]any{"keys": []string{"x", "Bogus"}}); r.OK || r.Error.Code != CodeUnknownKey {
		t.Fatalf("key with an unknown name: %+v", r)
	}
	c.ok("type", map[string]any{"text": "ok"})
	if got := lines(c.ok("screen", nil)); strings.Contains(got, "x") {
		t.Fatalf("part of a refused key request reached the program:\n%s", got)
	}
}

func TestStatusClearedOnExit(t *testing.T) {
	h := startServer(t, `printf '\033]7501;state=working:id=job\033\\'; sleep 0.3; exit 0`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"status": map[string]any{"state": "working"}, "timeout": "5s"})
	c.ok("wait", map[string]any{"exit": true, "timeout": "5s"})
	if r := c.call("wait", map[string]any{"status": map[string]any{"state": "working"}, "timeout": "500ms"}); r.OK {
		t.Fatalf("an exited program still reports working: %+v", r.Result)
	}
}

func TestWaitBadRegion(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	r := h.dial().call("wait", map[string]any{"text": "x", "region": map[string]any{"row": 100, "col": 0}, "timeout": "300ms"})
	if r.OK || r.Error.Code != CodeBadRequest {
		t.Fatalf("wait with a region outside the screen: %+v", r.Error)
	}
}

func TestUnknownFieldsRefusedEverywhere(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	c := h.dial()
	for _, op := range []string{"hello", "images", "status", "keyframe"} {
		if r := c.call(op, map[string]any{"bogus": 1}); r.OK || r.Error.Code != CodeBadRequest {
			t.Errorf("%s with an unknown field: %+v", op, r)
		}
	}
}

func TestDiffFutureRev(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	if r := h.dial().call("diff", map[string]any{"since": 9999}); r.OK || r.Error.Code != CodeBadRequest {
		t.Fatalf("diff since a future rev: %+v", r.Error)
	}
}

func TestEventsSinceZeroReplays(t *testing.T) {
	h := startServer(t, `i=0; while [ $i -lt 5 ]; do echo l$i; i=$((i+1)); sleep 0.02; done; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "l4", "timeout": "5s"})
	evs := readEvents(t, startEvents(t, h, map[string]any{"since": 0}), 1)
	if len(evs) == 0 || revOf(evs[0]) != 1 {
		t.Fatalf("events since 0 must start at rev 1: %v", evs)
	}
}

// A slow frame consumer still gets the final frames and then the exit, even
// though the server shuts down with the program.
func TestSlowConsumerGetsExit(t *testing.T) {
	h := startServerWith(t, `i=0; while [ $i -lt 120 ]; do echo l$i; i=$((i+1)); sleep 0.005; done; exit 9`, false, ServerOptions{ExitWithProgram: true})
	ev := startEvents(t, h, map[string]any{"since": 0, "frames": true})
	var last map[string]any
	n := 0
	for {
		e := readEvents(t, ev, 1)
		if len(e) == 0 {
			break
		}
		last, n = e[0], n+1
		time.Sleep(20 * time.Millisecond) // a slow viewer
	}
	if last["event"] != "exit" || last["exit"] != 9.0 {
		t.Fatalf("last event %v (of %d)", last, n)
	}
}

// A client that sends stop and leaves at once still stops the server.
func TestStopThenDisconnect(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	c := h.dial()
	b, _ := json.Marshal(map[string]any{"id": 1, "op": "stop"})
	c.conn.Write(append(b, '\n'))
	c.conn.Close()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(h.socket); os.IsNotExist(err) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the server kept running after a stop whose client left")
}

func TestLogPrivateWhenReused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "control.jsonl")
	os.WriteFile(p, []byte("old"), 0o644)
	l, err := OpenLog(p)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("reused control log is %v", fi.Mode().Perm())
	}
}
