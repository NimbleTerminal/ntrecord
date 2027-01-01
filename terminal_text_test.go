package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

// setTitle is what a terminal obeys: with an escape character, with the same
// thing as one 8-bit character, and ended by a bell.
const setTitle = "\x1b]0;OWNED\a\u009d0;OWNED\a"

// noControls fails if printing s would do anything but show text.
func noControls(t *testing.T, s string) {
	t.Helper()
	if !utf8.ValidString(s) {
		t.Errorf("output is not UTF-8: %q", s)
	}
	if i := strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }); i >= 0 {
		t.Errorf("output has a control character at %d: %q", i, s)
	}
}

// Names and patterns in someone else's tape, and the names of files, are shown
// by what they contain and never obeyed by the terminal.
func TestOutputNeverSendsControlCharacters(t *testing.T) {
	detachBinary(t)
	for name, c := range map[string]struct{ file, source string }{
		"output":           {"a.tape", "Output \"x" + setTitle + ".txt\"\nType \"a\"\n"},
		"missing source":   {"a.tape", "Source \"x" + setTitle + ".tape\"\n"},
		"missing program":  {"a.tape", "Output a.txt\nRequire \"x" + setTitle + "\"\n"},
		"wait pattern":     {"a.tape", "Output a.txt\nWait+Screen@50ms /x" + setTitle + "/\n"},
		"tape name":        {"x" + setTitle + ".tape", "Output a.txt\nType \"a\"\n"},
		"broken tape name": {"x" + setTitle + ".tape", "Bogus\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, c.file), []byte(c.source), 0o644); err != nil {
				t.Fatal(err)
			}
			var all strings.Builder
			for _, args := range [][]string{{"validate", c.file}, {c.file}} {
				cmd := exec.Command(builtBin, args...)
				cmd.Dir = dir
				out, _ := cmd.CombinedOutput() // some of these fail, and say why
				noControls(t, string(out))
				all.Write(out)
			}
			if want := `x\x1b]0;OWNED\a\u009d0;OWNED\a`; !strings.Contains(all.String(), want) {
				t.Errorf("output does not show the name as %s:\n%q", want, all.String())
			}
		})
	}
}

func TestRenderShowsTheOutputName(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.cast")
	if err := os.WriteFile(src, []byte("{\"version\":2,\"width\":20,\"height\":5}\n[0,\"o\",\"hi\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := runCLI(t, "render", src, "-o", filepath.Join(dir, "x"+setTitle+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	noControls(t, stderr)
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"demo.gif":           "demo.gif",
		"été 日本 👩‍💻 (1).gif": "été 日本 👩‍💻 (1).gif",
		`C:\x.gif "a"`:       `C:\x.gif "a"`,
		"two\n\tlines":       "two\n\tlines",
		"a\x1b[2Jb\r\x7f":    `a\x1b[2Jb\r\x7f`,
		"a\u009b2Jb":         `a\u009b2Jb`,
		"a\x9b2Jb\xff":       `a\x9b2Jb\xff`,
		"\uFFFD":             "\uFFFD",
	} {
		if got := printable(in); got != want {
			t.Errorf("printable(%q) = %q, want %q", in, got, want)
		}
	}
}

// JSON allows DEL and the 8-bit control characters as they are, and a program
// picks its own window title. Escaped, they are the same JSON.
func TestCtlJSONNeverSendsControlCharacters(t *testing.T) {
	lr := startLive(t, nil, `printf '\033]2;a\302\2332Jb\007ready'; sleep 30`)
	mustCtl(t, lr, "wait", "--text", "ready")
	const title = "a\u009b2Jb"
	out := mustCtl(t, lr, "--json", "screen")
	noControls(t, out)
	var got struct{ Result struct{ Title string } }
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Result.Title != title {
		t.Errorf("title = %q (%v), want it unchanged", got.Result.Title, err)
	}

	events := make(chan string, 1)
	go func() {
		out, _ := ctl(t, lr, "events", "--since", "0", "--frames")
		events <- out
	}()
	time.Sleep(200 * time.Millisecond) // events end with the session
	stopLive(t, lr)
	out = <-events
	noControls(t, out)
	if !strings.Contains(out, `a\u009b2Jb`) {
		t.Errorf("events do not show the title:\n%s", out)
	}

	var plain strings.Builder
	printResult(&plain, "status", json.RawMessage(`{"title":"`+title+`\u007f"}`))
	noControls(t, plain.String())
}
