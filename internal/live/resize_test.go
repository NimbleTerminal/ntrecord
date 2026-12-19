package live

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResizeOp(t *testing.T) {
	h := startServer(t, `trap 'stty size' WINCH; echo ready; while :; do sleep 0.05; done`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "ready", "timeout": "5s"})
	ev := startEvents(t, h, map[string]any{"frames": true})
	readEvents(t, ev, 1) // the current frame
	c.ok("resize", map[string]any{"cols": 30, "rows": 6})
	c.ok("wait", map[string]any{"text": "6 30", "timeout": "5s"})
	if hi := c.ok("hello", nil); hi["cols"] != 30.0 || hi["rows"] != 6.0 {
		t.Fatalf("hello after resize: %v", hi)
	}
	if scr := c.ok("screen", nil); scr["cols"] != 30.0 || len(scr["lines"].([]any)) != 6 {
		t.Fatalf("screen after resize: %v", scr)
	}
	if r := c.call("screen", map[string]any{"region": map[string]any{"row": 7, "col": 0}}); r.OK {
		t.Fatal("a region below the new last row was accepted")
	}
	sized := false
	for i := 0; i < 10 && !sized; i++ {
		e := readEvents(t, ev, 1)
		if len(e) == 0 {
			break
		}
		sized = e[0]["cols"] == 30.0 && e[0]["rows"] == 6.0
	}
	if !sized {
		t.Fatal("no frame event carried the new size")
	}
	for _, bad := range []map[string]any{{"cols": 0, "rows": 6}, {"cols": 30}, {"cols": 9000, "rows": 6}} {
		if r := c.call("resize", bad); r.OK || r.Error.Code != CodeBadRequest {
			t.Errorf("resize %v: %+v", bad, r)
		}
	}
	os.WriteFile(filepath.Join(h.dir, "session.json"), []byte(`{"program":["/bin/sh"],"cols":40,"rows":8}`), 0o600)
	var tape bytes.Buffer
	if err := ExportTape(h.dir, &tape); err != nil || !strings.Contains(tape.String(), "# resize 30x6") {
		t.Fatalf("export: %v\n%s", err, tape.String())
	}
}

func TestResizeReadOnlyWhenInteractive(t *testing.T) {
	h := startServer(t, `sleep 30`, true)
	if r := h.dial().call("resize", map[string]any{"cols": 30, "rows": 6}); r.OK || r.Error.Code != CodeReadOnly {
		t.Fatalf("resize of an interactive session: %+v", r)
	}
}
