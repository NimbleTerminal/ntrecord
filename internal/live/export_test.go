package live

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"nimbleterminal.dev/ntrecord/internal/record"
	"nimbleterminal.dev/ntrecord/internal/tape"
)

const menuScript = `printf 'menu\n'; read x; printf "chose:%s\n" "$x"; read y; printf "second:%s\n" "$y"; sleep 30`

// writeSessionJSON stands in for what ntrecord live writes.
func writeSessionJSON(t *testing.T, h *harness, script string) {
	t.Helper()
	data := `{"session":"test","program":["/bin/sh","-c",` + jsonString(script) + `],"cols":40,"rows":8}`
	if err := os.WriteFile(filepath.Join(h.dir, "session.json"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func jsonString(s string) string {
	var b bytes.Buffer
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

var frameSep = regexp.MustCompile(`(?m)^─{20,}$`)

func lastFrame(text string) string {
	parts := frameSep.Split(text, -1)
	for i := len(parts) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(parts[i]); s != "" {
			return s
		}
	}
	return ""
}

func TestExportReplays(t *testing.T) { exportAndReplay(t, menuScript) }

// On a busy machine the shell is slow to start, or to clear the launch command,
// which names the program's first text. A replay must not take that for the
// program's output and type before the program runs.
func TestExportReplaysWithASlowShell(t *testing.T) {
	for slow, delay := range map[string]string{"bash": "2", "clear": "0.5"} {
		t.Run(slow, func(t *testing.T) {
			path, err := exec.LookPath(slow)
			if err != nil {
				t.Skip(err)
			}
			bin := t.TempDir()
			// Some shells drop PS1 when they run a script.
			script := "#!/bin/sh\nsleep " + delay + "\nPS1='$ '\nexport PS1\nexec " + shellQuote(path) + " \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, slow), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			// "true; " keeps "menu" in one piece where the typed command wraps.
			exportAndReplay(t, "true; "+menuScript)
		})
	}
}

// exportAndReplay drives script, exports the session and replays the tape: it
// must end on the screen the session ended on.
func exportAndReplay(t *testing.T, script string) {
	t.Helper()
	h := startServer(t, script, false)
	writeSessionJSON(t, h, script)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "menu", "timeout": "5s"})
	c.ok("type", map[string]any{"text": "alpha"})
	c.ok("key", map[string]any{"keys": []string{"Enter"}})
	c.ok("wait", map[string]any{"text": "chose:alpha", "timeout": "5s"})
	c.ok("type", map[string]any{"text": `be"ta`})
	c.ok("key", map[string]any{"keys": []string{"Enter"}})
	c.ok("wait", map[string]any{"text": "second", "timeout": "5s"})
	replayMatches(t, h, c)
}

// replayMatches exports the session that c drives and replays the tape: it must
// end on the screen the session is on now.
func replayMatches(t *testing.T, h *harness, c *client) {
	t.Helper()
	var want []string
	for _, l := range c.ok("screen", nil)["lines"].([]any) {
		want = append(want, l.(string))
	}
	h.sv.Close() // flush the control log

	var buf bytes.Buffer
	if err := ExportTape(h.dir, &buf); err != nil {
		t.Fatal(err)
	}
	tp, err := tape.Parse(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("exported tape does not parse: %v\n%s", err, buf.String())
	}
	out := filepath.Join(t.TempDir(), "replay.txt")
	tp.Config.Outputs = []string{out}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := record.Run(ctx, record.Options{Config: tp.Config, Tape: tp}); err != nil {
		t.Fatalf("replay: %v\ntape:\n%s", err, buf.String())
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if g, w := lastFrame(string(got)), strings.TrimSpace(strings.Join(want, "\n")); g != w {
		t.Fatalf("replay ends on:\n%s\nthe session ended on:\n%s\ntape:\n%s", g, w, buf.String())
	}
}

// A wait on part of the screen stays one: the same text elsewhere must not end
// it early, and ^ and $ are the region's edges.
func TestExportReplaysRegionWaits(t *testing.T) {
	script := `printf 'ready soon\n'; sleep 1; printf '\033[6;1H| ready |\n'; read x; printf 'got:%s' "$x"; sleep 30`
	for name, text := range map[string]string{"text also elsewhere": "ready", "anchored": "^ready$"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := startServer(t, script, false)
			writeSessionJSON(t, h, script)
			c := h.dial()
			c.ok("wait", map[string]any{"text": text, "region": map[string]any{"row": 5, "col": 2, "rows": 1, "cols": 5}, "timeout": "5s"})
			c.ok("type", map[string]any{"text": "alpha"})
			c.ok("key", map[string]any{"keys": []string{"Enter"}})
			c.ok("wait", map[string]any{"text": "got:alpha", "timeout": "5s"})
			replayMatches(t, h, c)
		})
	}
}

// A wait --after does not match the text that was there before, in the replay
// either: not when it stays on the screen, and not when it goes away and comes
// back in the same place.
func TestExportReplaysWaitsAfter(t *testing.T) {
	answer := `read b; printf 'got %s' "$b"; sleep 30`
	enter := func(c *client) any {
		c.ok("type", map[string]any{"text": "one"})
		return c.ok("key", map[string]any{"keys": []string{"Enter"}})["before"]
	}
	for _, tc := range []struct {
		name, script string
		input        func(c *client) any // returns the revision to wait after
	}{
		{"printed again", `echo Ready; read a; sleep 1; echo "step $a"; echo Ready; ` + answer, enter},
		{"redrawn in place", `echo Ready; read a; sleep 1; printf '\033[2J\033[HBusy\n'; sleep 0.3; printf '\033[2J\033[HReady\n'; ` + answer, enter},
		{"an input of two tape commands", `echo Ready; read a; sleep 1; echo "step $a"; echo Ready; ` + answer, func(c *client) any {
			return c.ok("type", map[string]any{"text": "one\n"})["before"]
		}},
		{"no input in between", `echo Ready; sleep 1; echo Ready; ` + answer, func(c *client) any {
			return c.ok("wait", map[string]any{"text": "Ready"})["rev"]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := startServer(t, tc.script, false)
			writeSessionJSON(t, h, tc.script)
			c := h.dial()
			c.ok("wait", map[string]any{"text": "Ready", "timeout": "5s"})
			c.ok("wait", map[string]any{"text": "Ready", "after": tc.input(c), "timeout": "5s"})
			c.ok("type", map[string]any{"text": "two"})
			c.ok("key", map[string]any{"keys": []string{"Enter"}})
			c.ok("wait", map[string]any{"text": "got two", "timeout": "5s"})
			replayMatches(t, h, c)
		})
	}
}

// The wait after an input is for what that input made appear, also after the
// first input: not for a line that was there before it.
func TestExportWaitsForWhatTheFirstInputChanged(t *testing.T) {
	h := startServer(t, menuScript, false)
	writeSessionJSON(t, h, menuScript)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "menu", "timeout": "5s"})
	c.ok("type", map[string]any{"text": "alpha"})
	h.sv.Close()
	var buf bytes.Buffer
	if err := ExportTape(h.dir, &buf); err != nil {
		t.Fatal(err)
	}
	if want := "Type \"alpha\"\nWait+Screen@10s /alpha/\n"; !strings.Contains(buf.String(), want) {
		t.Fatalf("tape lacks %q:\n%s", want, buf.String())
	}
}

func TestExportQuotesSafely(t *testing.T) {
	var b strings.Builder
	writeType(&b, `a "double" 'single' `+"`back`")
	tp, err := tape.Parse(strings.NewReader("Set Shell bash\n" + b.String()))
	if err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	var typed strings.Builder
	for _, a := range tp.Actions {
		if a.Command == "Type" {
			typed.WriteString(a.Text)
		}
	}
	if typed.String() != `a "double" 'single' `+"`back`" {
		t.Fatalf("typed %q from:\n%s", typed.String(), b.String())
	}
}

func TestExportCommentsUnsupported(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	writeSessionJSON(t, h, `sleep 30`)
	c := h.dial()
	c.call("mouse", map[string]any{"action": "click", "row": 1, "col": 1})
	c.ok("wait", map[string]any{"stable": "100ms", "timeout": "5s"})
	c.ok("mark", map[string]any{"note": "checkpoint"})
	h.sv.Close()
	var buf bytes.Buffer
	if err := ExportTape(h.dir, &buf); err != nil {
		t.Fatal(err)
	}
	s := buf.String()
	for _, want := range []string{"# mark: checkpoint", "# wait stable"} {
		if !strings.Contains(s, want) {
			t.Fatalf("tape lacks %q:\n%s", want, s)
		}
	}
	if _, err := tape.Parse(strings.NewReader(s)); err != nil {
		t.Fatalf("tape does not parse: %v\n%s", err, s)
	}
}

func TestTapeKeyNames(t *testing.T) {
	for k, want := range map[string]bool{"F": false, "F0": false, "F5": true, "F25": true, "F26": false, "Ctrl+F": true, "Down": true, "Shift+Tab": true, "Hyper+X": false} {
		if got := tapeKey(k); got != want {
			t.Errorf("tapeKey(%q) = %v", k, got)
		}
	}
}

func TestEscapeSlash(t *testing.T) {
	for in, want := range map[string]string{`a/b`: `a\/b`, `https:\/\/x`: `https:\/\/x`, `a\\/b`: `a\\\/b`, `plain`: `plain`} {
		if got := escapeSlash(in); got != want {
			t.Errorf("escapeSlash(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExportAwkwardInputsParse(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "session.json"), []byte(`{"program":["/bin/sh"],"cols":40,"rows":8}`), 0o644)
	log := strings.Join([]string{
		`{"t":0.1,"op":"wait","args":{"text":"https:\\/\\/x"},"ok":true}`,
		`{"t":0.2,"op":"key","args":{"keys":["F","F0","F7","Shift+F"]},"ok":true,"screen_after":["x"]}`,
		`{"t":0.3,"op":"wait","args":{"text":"two\nlines"},"ok":true}`,
		`{"t":0.4,"op":"wait","args":{"text":"a/b"},"ok":true}`,
	}, "\n") + "\n"
	os.WriteFile(filepath.Join(dir, "control.jsonl"), []byte(log), 0o644)
	var buf bytes.Buffer
	if err := ExportTape(dir, &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := tape.Parse(bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatalf("exported tape does not parse: %v\n%s", err, buf.String())
	}
	s := buf.String()
	for _, want := range []string{`/https:\/\/x/`, `/a\/b/`, "F7\n", "# wait /two"} {
		if !strings.Contains(s, want) {
			t.Errorf("tape lacks %q:\n%s", want, s)
		}
	}
}

// A tape keeps the starting size, so a region that only a resized screen had
// has no equivalent: the replay could only fail on it.
func TestExportRegionWaitOutsideTheTapesScreen(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "session.json"), []byte(`{"program":["/bin/sh"],"cols":40,"rows":8}`), 0o644)
	log := strings.Join([]string{
		`{"t":0.1,"op":"resize","args":{"cols":60,"rows":20},"ok":true}`,
		`{"t":0.2,"op":"wait","args":{"text":"low","region":{"row":7,"col":0,"rows":2}},"ok":true}`,
		`{"t":0.3,"op":"wait","args":{"text":"wide","region":{"row":0,"col":30,"cols":11}},"ok":true}`,
		`{"t":0.4,"op":"wait","args":{"text":"corner","region":{"row":7,"col":39,"rows":1,"cols":1}},"ok":true}`,
		`{"t":0.5,"op":"wait","args":{"text":"a/b","region":{"row":2,"col":3}},"ok":true}`,
	}, "\n") + "\n"
	os.WriteFile(filepath.Join(dir, "control.jsonl"), []byte(log), 0o644)
	var buf bytes.Buffer
	if err := ExportTape(dir, &buf); err != nil {
		t.Fatal(err)
	}
	s := buf.String()
	if _, err := tape.Parse(strings.NewReader(s)); err != nil {
		t.Fatalf("exported tape does not parse: %v\n%s", err, s)
	}
	for _, want := range []string{
		"\n# wait /low/ in region 7,0,2 (outside the tape's 40x8 screen)\n",
		"\n# wait /wide/ in region 0,30,0,11 (outside the tape's 40x8 screen)\n",
		"\nWait+Region@30s 7,39,1,1 /corner/\n",
		"\nWait+Region@30s 2,3 /a\\/b/\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("tape lacks %q:\n%s", want, s)
		}
	}
}

// A tape has no revisions, so new counts back over the tape's own input
// commands to the one the wait's revision is from before.
func TestExportWaitAfterRevisions(t *testing.T) {
	for _, tc := range []struct{ name, log, want string }{
		{"the input's before",
			`{"op":"key","args":{"keys":["Enter"]},"ok":true,"rev_before":3,"rev_after":5}`,
			`{"text":"x","after":3}` + "\tWait+Screen@30s new /x/"},
		{"an input of several commands",
			`{"op":"key","args":{"keys":["Down","Down","Enter"]},"ok":true,"rev_before":3,"rev_after":5}`,
			`{"text":"x","after":3,"scope":"Line"}` + "\tWait+Line@30s new=3 /x/"},
		{"a paste of two lines",
			`{"op":"paste","args":{"text":"a\nb"},"ok":true,"rev_before":3,"rev_after":5}`,
			`{"text":"x","after":3}` + "\tWait+Screen@30s new=3 /x/"},
		{"an earlier input",
			`{"op":"type","args":{"text":"a"},"ok":true,"rev_before":3,"rev_after":4}
{"op":"key","args":{"keys":["Enter"]},"ok":true,"rev_before":4,"rev_after":5}`,
			`{"text":"x","after":3,"region":{"row":1,"col":2}}` + "\tWait+Region@30s 1,2 new=2 /x/"},
		{"an input that changed nothing yet",
			`{"op":"wait","args":{"text":"y"},"ok":true,"rev_before":2,"rev_after":3}
{"op":"key","args":{"keys":["Enter"]},"ok":true,"rev_before":3,"rev_after":3}`,
			`{"text":"x","after":3}` + "\tWait+Screen@30s new /x/"},
		{"a refused input does not count",
			`{"op":"key","args":{"keys":["Enter"]},"ok":true,"rev_before":3,"rev_after":5}
{"op":"key","args":{"keys":["Nope"]},"ok":false,"rev_before":5,"rev_after":5}`,
			`{"text":"x","after":3}` + "\tWait+Screen@30s new /x/"},
		{"an earlier wait's revision",
			`{"op":"key","args":{"keys":["Enter"]},"ok":true,"rev_before":1,"rev_after":2}
{"op":"wait","args":{"text":"y"},"ok":true,"rev_before":2,"rev_after":4}`,
			`{"text":"x","after":4}` + "\tWait+Screen@30s new=0 /x/"},
		{"an earlier wait's revision, then an input",
			`{"op":"wait","args":{"text":"y"},"ok":true,"rev_before":2,"rev_after":4}
{"op":"key","args":{"keys":["Enter"]},"ok":true,"rev_before":6,"rev_after":7}`,
			`{"text":"x","after":4}` + "\tWait+Screen@30s new /x/"},
		// Everything is new since the blank screen the replay starts on too.
		{"the blank screen",
			`{"op":"hello","ok":true,"rev_before":0,"rev_after":0}`,
			`{"text":"x","after":0}` + "\tWait+Screen@30s /x/"},
		// Nothing would bring new text to the replay, which leaves these out.
		{"an input tapes don't have",
			`{"op":"mouse","args":{"action":"click","row":1,"col":1},"ok":true,"rev_before":3,"rev_after":5}`,
			`{"text":"x","after":3}` + "\tWait+Screen@30s /x/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, want, _ := strings.Cut(tc.want, "\t")
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "session.json"), []byte(`{"program":["/bin/sh"],"cols":40,"rows":8}`), 0o644)
			log := tc.log + "\n" + `{"op":"wait","args":` + args + `,"ok":true,"rev_before":8,"rev_after":9}` + "\n"
			os.WriteFile(filepath.Join(dir, "control.jsonl"), []byte(log), 0o644)
			var buf bytes.Buffer
			if err := ExportTape(dir, &buf); err != nil {
				t.Fatal(err)
			}
			if _, err := tape.Parse(bytes.NewReader(buf.Bytes())); err != nil {
				t.Fatalf("exported tape does not parse: %v\n%s", err, buf.String())
			}
			if !strings.Contains(buf.String(), "\n"+want+"\n") {
				t.Fatalf("tape lacks %q:\n%s", want, buf.String())
			}
		})
	}
}
