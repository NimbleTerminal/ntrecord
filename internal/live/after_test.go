package live

import (
	"strings"
	"testing"
	"time"
)

// pressEnter waits for the program's text, then presses Enter once the screen
// is quiet, and returns the revision from before it.
func pressEnter(c *client, text string) any {
	c.t.Helper()
	c.ok("wait", map[string]any{"text": text, "timeout": "10s"})
	c.ok("wait", map[string]any{"stable": "200ms"})
	return c.ok("key", map[string]any{"keys": []string{"Enter"}, "settle": "0s"})["before"]
}

// matchedScreen is the screen a wait matched on.
func matchedScreen(t *testing.T, h *harness, res map[string]any) string {
	t.Helper()
	snap, ok := h.s.Snapshot(uint64(res["rev"].(float64)))
	if !ok {
		t.Fatalf("rev %v is no longer kept", res["rev"])
	}
	return strings.Join(snap.State.Lines, "\n")
}

// New output at the bottom of a full screen moves the old text up a few rows,
// which does not make it new.
func TestWaitAfterIgnoresTextThatScrolled(t *testing.T) {
	h := startServer(t, `stty -echo; for i in 1 2 3 4 5 6; do echo "old $i"; done; echo "BUILD OK"; printf '$'; read x
echo; echo compiling; sleep 1; echo linking; echo "BUILD OK"; sleep 30`, false)
	c := h.dial()
	before := pressEnter(c, `\$`)
	res := c.ok("wait", map[string]any{"text": "BUILD OK", "after": before, "timeout": "10s"})
	if s := matchedScreen(t, h, res); !strings.Contains(s, "linking") {
		t.Fatalf("matched the old text, scrolled:\n%s", s)
	}
}

// A full-screen program scrolls its log by drawing it again a row higher.
func TestWaitAfterIgnoresTextRedrawnARowHigher(t *testing.T) {
	h := startServer(t, `stty -echo; printf '\033[?1049h\033[Hlog:\r\none\r\ntwo\r\nBUILD OK\r\nthree\r\nkeys: q'; read x
printf '\033[2;1Htwo\033[K\r\nBUILD OK\033[K\r\nthree\033[K\r\nfour\033[K'; sleep 1; printf '\033[2;1HBUILD OK\033[K\r\nthree\033[K\r\nfour\033[K\r\nBUILD OK\033[K'; sleep 30`, false)
	c := h.dial()
	before := pressEnter(c, "keys: q")
	res := c.ok("wait", map[string]any{"text": "BUILD OK", "after": before, "timeout": "10s"})
	if s := matchedScreen(t, h, res); strings.Count(s, "BUILD OK") != 2 {
		t.Fatalf("matched the old text, moved up a row:\n%s", s)
	}
}

// The same command run again at the bottom of the screen ends with the same
// text on the same rows, but it is new.
func TestWaitAfterMatchesTheSameOutputAgain(t *testing.T) {
	h := startServer(t, `stty -echo; for i in 1 2 3 4 5 6; do echo "old $i"; done; echo "BUILD OK"; printf '$'; read x
printf '\r\nBUILD OK\r\n$'; sleep 30`, false)
	c := h.dial()
	before := pressEnter(c, `\$`)
	c.ok("wait", map[string]any{"text": "BUILD OK", "after": before, "timeout": "3s"})
}

// However many revisions have gone by, text and a status that have not
// changed are still old.
func TestWaitAfterRemembersPastTheHistory(t *testing.T) {
	h := startServer(t, `stty -echo; printf '\033]7501;state=done\033\\Done\r\nready\r\n'; read x
i=0; while [ $i -lt 400 ]; do printf "\rspin $i"; i=$((i+1)); sleep 0.002; done; printf '\033[2J\033[Hbusy'; sleep 0.3; printf '\033]7501;state=working\033\\'; sleep 0.3; printf '\033]7501;state=done\033\\\033[HDone again'; sleep 30`, false)
	c := h.dial()
	before := pressEnter(c, "ready")
	for deadline := time.Now().Add(20 * time.Second); h.s.Oldest() <= uint64(before.(float64)); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Skip("history not exceeded")
		}
	}
	text := map[string]any{"text": "Done", "after": before, "timeout": "0s"}
	status := map[string]any{"status": map[string]any{"state": "done"}, "after": before, "timeout": "0s"}
	if r := c.call("wait", text); r.OK {
		t.Errorf("matched text that never changed: %+v", r.Result)
	}
	if r := c.call("wait", status); r.OK {
		t.Errorf("matched a status that never changed: %+v", r.Result)
	}
	text["timeout"], status["timeout"] = "20s", "20s"
	if s := matchedScreen(t, h, c.ok("wait", text)); !strings.Contains(s, "Done again") {
		t.Errorf("matched:\n%s", s)
	}
	c.ok("wait", status)
}
