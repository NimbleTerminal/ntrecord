package live

import (
	"bytes"
	"context"
	"os"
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
func writeSessionJSON(t *testing.T, h *harness) {
	t.Helper()
	data := `{"session":"test","program":["/bin/sh","-c",` + jsonString(menuScript) + `],"cols":40,"rows":8}`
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

func TestExportReplays(t *testing.T) {
	h := startServer(t, menuScript, false)
	writeSessionJSON(t, h)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "menu", "timeout": "5s"})
	c.ok("type", map[string]any{"text": "alpha"})
	c.ok("key", map[string]any{"keys": []string{"Enter"}})
	c.ok("wait", map[string]any{"text": "chose:alpha", "timeout": "5s"})
	c.ok("type", map[string]any{"text": `be"ta`})
	c.ok("key", map[string]any{"keys": []string{"Enter"}})
	c.ok("wait", map[string]any{"text": "second", "timeout": "5s"})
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
	writeSessionJSON(t, h)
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
