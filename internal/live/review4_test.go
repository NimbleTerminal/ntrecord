package live

import (
	"net"
	"os"
	"testing"
)

// An old server finishing its shutdown must not remove a new server's socket
// at the same path.
func TestCloseKeepsReplacementSocket(t *testing.T) {
	a := startServer(t, `sleep 30`, false)
	os.Remove(a.socket) // what the next live does with a socket nobody answers
	b, err := Listen(a.socket, a.s, t.TempDir(), ServerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	a.sv.Close()
	c, err := net.Dial("unix", a.socket)
	if err != nil {
		t.Fatalf("the new server became unreachable: %v", err)
	}
	c.Close()
}

func TestEventsFutureSince(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	evs := readEvents(t, startEvents(t, h, map[string]any{"since": 100}), 1)
	if len(evs) != 1 || evs[0]["ok"] != false {
		t.Fatalf("events since a future rev: %v", evs)
	}
	if e, _ := evs[0]["error"].(map[string]any); e["code"] != CodeBadRequest {
		t.Fatalf("events since a future rev: %v", evs)
	}
}

func TestEventsFreshFramesStartAtRevZero(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	evs := readEvents(t, startEvents(t, h, map[string]any{"frames": true}), 1)
	if len(evs) != 1 || evs[0]["event"] != "rev" || evs[0]["rev"] != 0.0 || evs[0]["lines"] == nil {
		t.Fatalf("a fresh subscriber on a blank screen: %v", evs)
	}
}

func TestRegionMustFitScreen(t *testing.T) {
	h := startServer(t, `sleep 30`, false) // 40x8
	c := h.dial()
	for _, g := range []map[string]any{
		{"row": 7, "col": 0, "rows": 3, "cols": 1},
		{"row": 0, "col": 39, "rows": 1, "cols": 2},
	} {
		if r := c.call("screen", map[string]any{"region": g}); r.OK || r.Error.Code != CodeBadRequest {
			t.Errorf("screen region %v: %+v", g, r.Error)
		}
		if r := c.call("screen", map[string]any{"region": g, "rev": 0}); r.OK || r.Error.Code != CodeBadRequest {
			t.Errorf("screen rev 0 region %v: %+v", g, r.Error)
		}
		if r := c.call("wait", map[string]any{"text": "x", "region": g, "timeout": "200ms"}); r.OK || r.Error.Code != CodeBadRequest {
			t.Errorf("wait region %v: %+v", g, r.Error)
		}
	}
	c.ok("screen", map[string]any{"region": map[string]any{"row": 7, "col": 0, "rows": 1, "cols": 40}})
}
