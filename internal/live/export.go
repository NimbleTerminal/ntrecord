package live

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"nimbleterminal.dev/ntrecord/internal/tape"
)

type exportLine struct {
	T            float64         `json:"t"`
	Op           string          `json:"op"`
	Args         json.RawMessage `json:"args"`
	OK           bool            `json:"ok"`
	RevBefore    uint64          `json:"rev_before"`
	RevAfter     uint64          `json:"rev_after"`
	ScreenBefore []string        `json:"screen_before"`
	ScreenAfter  []string        `json:"screen_after"`
}

type exportSession struct {
	Program []string `json:"program"`
	Cols    int      `json:"cols"`
	Rows    int      `json:"rows"`
	Theme   string   `json:"theme"`
}

// ExportTape writes a VHS tape that replays an agent's session from dir
// (session.json and control.jsonl). The program starts on a blank screen, its
// launch command gone, so the tape's waits see only its own output; after each
// input the tape waits for a line that input made appear, so the replay is
// reliable at any speed. Ops with no tape equivalent become comments.
func ExportTape(dir string, w io.Writer) error {
	var sess exportSession
	data, err := os.ReadFile(filepath.Join(dir, "session.json"))
	if err != nil {
		return fmt.Errorf("export: %w", err)
	}
	if err := json.Unmarshal(data, &sess); err != nil {
		return fmt.Errorf("export: session.json: %w", err)
	}
	f, err := os.Open(filepath.Join(dir, "control.jsonl"))
	if err != nil {
		return fmt.Errorf("export: %w", err)
	}
	defer f.Close()
	var b strings.Builder
	b.WriteString("# Exported from an ntrecord live session.\n")
	b.WriteString("Set Shell bash\n")
	fmt.Fprintf(&b, "Set Columns %d\nSet Rows %d\n", sess.Cols, sess.Rows)
	if sess.Theme != "" {
		writeQuoted(&b, "Set Theme ", sess.Theme)
	}
	// The launch command can hold the very text the first wait looks for. So the
	// shell clears it and stops at read, and only once the tape has seen the
	// blank screen does Enter start the program. The prompt comes first: the
	// screen of a shell that is still starting is blank too.
	b.WriteString("Set TypingSpeed 10ms\nHide\nWait+Screen@10s /\\S/\n")
	quoted := make([]string, len(sess.Program))
	for i, a := range sess.Program {
		quoted[i] = shellQuote(a)
	}
	writeType(&b, "stty -echo; clear; read; stty echo; exec "+strings.Join(quoted, " "))
	b.WriteString("Enter\nWait+Screen@10s /^\\s*$/\nEnter\n")
	shown := false
	show := func(afterWait bool) {
		if shown {
			return
		}
		if !afterWait {
			b.WriteString("Sleep 500ms\n")
		}
		b.WriteString("Show\n")
		shown = true
	}
	shots := 0
	var ops exportOps
	input := func(e exportLine, write func()) {
		show(false)
		start := b.Len()
		write()
		ops.typed(b.String()[start:])
		waitForNew(&b, e)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	for sc.Scan() {
		var e exportLine
		if json.Unmarshal(sc.Bytes(), &e) != nil || !e.OK {
			continue
		}
		ops.add(e)
		switch e.Op {
		case "wait":
			var a WaitArgs
			json.Unmarshal(e.Args, &a)
			switch {
			case strings.ContainsAny(a.Text, "\r\n"):
				fmt.Fprintf(&b, "# wait /%s/ (spans lines; no tape equivalent)\n", strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(a.Text))
			case a.Text != "":
				cmd, what := "Wait+Screen", ""
				if a.Scope == "Line" {
					cmd = "Wait+Line"
				} else if a.Region != nil {
					g := tape.Region(*a.Region)
					if !g.Fits(sess.Cols, sess.Rows) { // the session was resized
						fmt.Fprintf(&b, "# wait /%s/ in region %s (outside the tape's %dx%d screen)\n", a.Text, g, sess.Cols, sess.Rows)
						continue
					}
					cmd, what = "Wait+Region", " "+g.String()
				}
				if a.After != nil {
					what += ops.since(*a.After)
				}
				fmt.Fprintf(&b, "%s@%s%s /%s/\n", cmd, tapeTimeout(a.Timeout), what, escapeSlash(a.Text))
				show(true)
			case a.Stable > 0:
				fmt.Fprintf(&b, "# wait stable %s (no tape equivalent)\n", time.Duration(a.Stable))
			case a.Exit:
				b.WriteString("# wait exit (no tape equivalent)\n")
			default:
				b.WriteString("# wait status (not exported)\n")
			}
		case "key":
			var a KeyArgs
			json.Unmarshal(e.Args, &a)
			input(e, func() { writeKeys(&b, a) })
		case "type":
			var a TypeArgs
			json.Unmarshal(e.Args, &a)
			input(e, func() { writeType(&b, a.Text) })
		case "paste":
			var a PasteArgs
			json.Unmarshal(e.Args, &a)
			input(e, func() {
				b.WriteString("# pasted:\n")
				writeType(&b, a.Text)
			})
		case "mouse":
			var a MouseArgs
			json.Unmarshal(e.Args, &a)
			fmt.Fprintf(&b, "# mouse %s at row %d col %d (no tape equivalent)\n", a.Action, a.Row, a.Col)
		case "shot":
			shots++
			fmt.Fprintf(&b, "Screenshot shot%d.png\n", shots)
		case "resize":
			var a ResizeArgs
			json.Unmarshal(e.Args, &a)
			fmt.Fprintf(&b, "# resize %dx%d (no tape equivalent: a tape keeps one size)\n", a.Cols, a.Rows)
		case "mark":
			var a MarkArgs
			json.Unmarshal(e.Args, &a)
			fmt.Fprintf(&b, "# mark: %s\n", strings.ReplaceAll(a.Note, "\n", " "))
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	show(false)
	b.WriteString("Sleep 500ms\n")
	_, err = io.WriteString(w, b.String())
	return err
}

// exportOps is the session's ops so far, to say in a tape's terms what a
// wait's "after" revision is. A tape has no revisions: its new=N counts back
// over its own input commands, of which one op can make several.
type exportOps struct {
	ops      []exportOp
	commands int // input commands the tape has so far
}

type exportOp struct {
	before, after uint64
	input         bool
	commands      int // input commands the tape had before it
}

func (x *exportOps) add(e exportLine) {
	x.ops = append(x.ops, exportOp{before: e.RevBefore, after: e.RevAfter, input: inputOps[e.Op], commands: x.commands})
}

// typed counts the input commands in what an op added to the tape.
func (x *exportOps) typed(lines string) {
	for l := range strings.Lines(lines) {
		if !strings.HasPrefix(l, "#") {
			x.commands++
		}
	}
}

// since is the " new" or " new=N" that makes a tape's wait match only what
// appeared after revision rev, or "" when any text will do.
func (x *exportOps) since(rev uint64) string {
	// Usually rev is the "before" of an input op.
	i := slices.IndexFunc(x.ops, func(o exportOp) bool { return o.input && o.before == rev })
	if i < 0 {
		for j, o := range x.ops {
			if o.after <= rev {
				i = j + 1
			}
		}
		if i < 0 || rev == 0 {
			return "" // from the blank screen on, everything is new
		}
	}
	n := 0
	if i < len(x.ops) {
		n = x.commands - x.ops[i].commands
	}
	switch {
	case n == 1:
		return " new"
	case n == 0 && slices.ContainsFunc(x.ops[i:], func(o exportOp) bool { return o.input }):
		return "" // the tape leaves that input out, so nothing new will come of it
	}
	return fmt.Sprintf(" new=%d", n)
}

func tapeTimeout(d *Duration) string {
	switch {
	case d == nil:
		return defaultWaitTimeout.String()
	case *d == 0:
		return "10s" // it was already there, but a replay may be slower
	}
	return time.Duration(*d).String()
}

// escapeSlash escapes the slashes that would end a tape regex literal,
// leaving ones already escaped alone.
func escapeSlash(re string) string {
	var b strings.Builder
	for i := 0; i < len(re); i++ {
		switch c := re[i]; {
		case c == '\\' && i+1 < len(re):
			b.WriteByte(c)
			i++
			b.WriteByte(re[i])
		case c == '/':
			b.WriteString(`\/`)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// waitForNew waits for the first line the input made appear; with none, it
// pauses briefly.
func waitForNew(b *strings.Builder, e exportLine) {
	seen := map[string]bool{}
	for _, l := range e.ScreenBefore {
		seen[strings.TrimSpace(l)] = true
	}
	for _, l := range e.ScreenAfter {
		l = strings.TrimSpace(l)
		if l != "" && !seen[l] {
			fmt.Fprintf(b, "Wait+Screen@10s /%s/\n", escapeSlash(regexp.QuoteMeta(l)))
			return
		}
	}
	b.WriteString("Sleep 300ms\n")
}

var tapeKeys = map[string]bool{"Enter": true, "Tab": true, "Space": true, "Backspace": true, "Delete": true, "Insert": true,
	"Escape": true, "Home": true, "End": true, "Up": true, "Down": true, "Left": true, "Right": true, "PageUp": true, "PageDown": true}

func writeKeys(b *strings.Builder, a KeyArgs) {
	repeat := max(a.Repeat, 1)
	at := ""
	if a.Interval > 0 {
		at = "@" + time.Duration(a.Interval).String()
	}
	if repeat > 1 && len(a.Keys) == 1 && tapeKey(a.Keys[0]) {
		fmt.Fprintf(b, "%s%s %d\n", a.Keys[0], at, repeat)
		return
	}
	for i := 0; i < repeat; i++ {
		for _, k := range a.Keys {
			if tapeKey(k) {
				fmt.Fprintf(b, "%s%s\n", k, at)
			} else if utf8.RuneCountInString(k) == 1 {
				writeType(b, k)
			} else {
				fmt.Fprintf(b, "# key %s (no tape equivalent)\n", k)
			}
		}
	}
}

func tapeKey(k string) bool {
	if tapeKeys[k] {
		return true
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(k, "F")); err == nil && strings.HasPrefix(k, "F") && k[1] != '0' {
		return n >= 1 && n <= 25
	}
	parts := strings.Split(k, "+")
	if len(parts) < 2 {
		return false
	}
	for _, m := range parts[:len(parts)-1] {
		if m != "Ctrl" && m != "Alt" && m != "Shift" {
			return false
		}
	}
	last := parts[len(parts)-1]
	return tapeKeys[last] || utf8.RuneCountInString(last) == 1
}

// writeType writes Type commands for text: newlines become Enter, and each
// literal uses a delimiter it does not contain, splitting where a stretch
// would contain all three.
func writeType(b *strings.Builder, text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			b.WriteString("Enter\n")
		}
		for _, seg := range splitForQuotes(line) {
			writeQuoted(b, "Type ", seg)
		}
	}
}

func splitForQuotes(s string) []string {
	var out []string
	var cur strings.Builder
	have := map[rune]bool{}
	for _, r := range s {
		if r == '"' || r == '\'' || r == '`' {
			if !have[r] && len(have) == 2 {
				out = append(out, cur.String())
				cur.Reset()
				have = map[rune]bool{}
			}
			have[r] = true
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func writeQuoted(b *strings.Builder, prefix, s string) {
	if s == "" {
		return
	}
	for _, d := range []string{`"`, `'`, "`"} {
		if !strings.Contains(s, d) {
			fmt.Fprintf(b, "%s%s%s%s\n", prefix, d, s, d)
			return
		}
	}
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:@,+") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
