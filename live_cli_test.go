package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/creack/pty"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// shortDir is a private directory with a short path: Unix socket paths are limited.
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ntl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

type liveRun struct {
	info string
	dir  string
	done chan error
	out  *bytes.Buffer
}

func startLive(t *testing.T, extra []string, script string) *liveRun {
	t.Helper()
	sd := shortDir(t)
	lr := &liveRun{info: filepath.Join(sd, "info.json"), dir: filepath.Join(t.TempDir(), "sess"), done: make(chan error, 1), out: &bytes.Buffer{}}
	args := append([]string{"live", "--info", lr.info, "--dir", lr.dir, "--socket", filepath.Join(sd, "s.sock"), "--cols", "40", "--rows", "8"}, extra...)
	args = append(args, "--", "/bin/sh", "-c", script)
	go func() { lr.done <- run(args, lr.out, &bytes.Buffer{}) }()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(lr.info); err == nil {
			return lr
		}
		select {
		case err := <-lr.done:
			t.Fatalf("live exited early: %v", err)
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("live never wrote its info file")
	return nil
}

func ctl(t *testing.T, lr *liveRun, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(append([]string{"ctl", "--info", lr.info}, args...), &out, &bytes.Buffer{})
	return out.String(), err
}

func mustCtl(t *testing.T, lr *liveRun, args ...string) string {
	t.Helper()
	out, err := ctl(t, lr, args...)
	if err != nil {
		t.Fatalf("ctl %v: %v", args, err)
	}
	return out
}

// stopLive stops the session and waits for live to finish writing.
func stopLive(t *testing.T, lr *liveRun) {
	t.Helper()
	mustCtl(t, lr, "stop")
	select {
	case <-lr.done:
	case <-time.After(10 * time.Second):
		t.Fatal("live still running after stop")
	}
}

func exitCodeOf(err error) int {
	var ce *codedError
	if errors.As(err, &ce) {
		return ce.code
	}
	if err != nil {
		return 1
	}
	return 0
}

func TestLiveAndCtlEndToEnd(t *testing.T) {
	lr := startLive(t, nil, `printf 'menu: a b\n'; read x; printf "got:%s\n" "$x"; sleep 30`)
	mustCtl(t, lr, "wait", "--text", "menu", "--timeout", "5s")
	mustCtl(t, lr, "type", "abc")
	mustCtl(t, lr, "key", "Enter")
	mustCtl(t, lr, "wait", "--text", "got:abc", "--timeout", "5s")
	if out := mustCtl(t, lr, "screen"); !strings.Contains(out, "got:abc") {
		t.Fatalf("screen:\n%s", out)
	}
	if out := mustCtl(t, lr, "--json", "hello"); !strings.Contains(out, `"protocol":"ntrecord.live/v1"`) {
		t.Fatalf("hello --json: %s", out)
	}
	mustCtl(t, lr, "mark", "done typing")
	mustCtl(t, lr, "keyframe")
	mustCtl(t, lr, "stop")
	select {
	case err := <-lr.done:
		if err != nil && !strings.Contains(err.Error(), "hangup") && !strings.Contains(err.Error(), "signal") {
			t.Fatalf("live returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("live still running after stop")
	}
	for _, f := range []string{"session.json", "session.cast", "control.jsonl", "keyframes"} {
		if _, err := os.Stat(filepath.Join(lr.dir, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	var sj map[string]any
	data, _ := os.ReadFile(filepath.Join(lr.dir, "session.json"))
	if json.Unmarshal(data, &sj) != nil || sj["end"] == nil {
		t.Fatalf("session.json not finalized: %s", data)
	}
}

func TestCtlExitCodes(t *testing.T) {
	lr := startLive(t, nil, `cat`)
	if _, err := ctl(t, lr, "frobnicate"); exitCodeOf(err) != 2 {
		t.Fatalf("unknown op: %v", err)
	}
	if _, err := ctl(t, lr, "key", "NotAKey"); exitCodeOf(err) != 1 {
		t.Fatalf("failed request: %v", err)
	}
	if _, err := ctl(t, lr, "wait", "--text", "NEVER", "--timeout", "200ms"); exitCodeOf(err) != 3 {
		t.Fatalf("wait timeout: %v", err)
	}
	stopLive(t, lr)
}

func TestLiveRefusesUnsafeSocketDir(t *testing.T) {
	sd := shortDir(t)
	open := filepath.Join(sd, "open")
	os.Mkdir(open, 0o777)
	os.Chmod(open, 0o777)
	err := run([]string{"live", "--socket", filepath.Join(open, "s.sock"), "--dir", t.TempDir(), "--", "/bin/sh", "-c", "sleep 1"}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "writable by others") {
		t.Fatalf("err = %v", err)
	}
}

func TestLiveReplacesStaleSocket(t *testing.T) {
	sd := shortDir(t)
	sock := filepath.Join(sd, "s.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	l.Close() // leaves a socket file nobody listens on
	info := filepath.Join(sd, "info.json")
	done := make(chan error, 1)
	go func() {
		done <- run([]string{"live", "--socket", sock, "--info", info, "--dir", t.TempDir(), "--", "/bin/sh", "-c", "sleep 30"}, &bytes.Buffer{}, &bytes.Buffer{})
	}()
	lr := &liveRun{info: info, done: done}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(info); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("live refused a stale socket: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("live never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	stopLive(t, lr)
}

func TestLiveRefusesLiveSocket(t *testing.T) {
	lr := startLive(t, nil, `sleep 30`)
	var info map[string]any
	data, _ := os.ReadFile(lr.info)
	json.Unmarshal(data, &info)
	err := run([]string{"live", "--socket", info["socket"].(string), "--dir", t.TempDir(), "--", "/bin/sh", "-c", "sleep 1"}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "is in use by another ntrecord live session") {
		t.Fatalf("err = %v", err)
	}
	stopLive(t, lr)
}

func TestInfoFile(t *testing.T) {
	lr := startLive(t, nil, `sleep 30`)
	var info map[string]any
	data, err := os.ReadFile(lr.info)
	if err != nil || json.Unmarshal(data, &info) != nil {
		t.Fatalf("info: %v %s", err, data)
	}
	for _, k := range []string{"socket", "pid", "dir", "session"} {
		if info[k] == nil {
			t.Fatalf("info lacks %s: %v", k, info)
		}
	}
	stopLive(t, lr)
}

func TestUsageNamesLiveAndCtl(t *testing.T) {
	var out bytes.Buffer
	run(nil, &out, &bytes.Buffer{})
	if !strings.Contains(out.String(), "ntrecord live") || !strings.Contains(out.String(), "ntrecord ctl") {
		t.Fatalf("usage:\n%s", out.String())
	}
}

func TestLiveRefusesNonSocketPath(t *testing.T) {
	sd := shortDir(t)
	notes := filepath.Join(sd, "notes.md")
	os.WriteFile(notes, []byte("keep me"), 0o600)
	err := run([]string{"live", "--socket", notes, "--dir", t.TempDir(), "--", "/bin/sh", "-c", "sleep 1"}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(notes); string(b) != "keep me" {
		t.Fatal("a regular file at the --socket path was deleted")
	}
}

func TestInteractiveEndsWithProgram(t *testing.T) {
	sd := shortDir(t)
	done := make(chan error, 1)
	go func() {
		done <- run([]string{"live", "--interactive", "--socket", filepath.Join(sd, "s.sock"), "--dir", t.TempDir(), "--", "/bin/sh", "-c", "sleep 0.2"}, &bytes.Buffer{}, &bytes.Buffer{})
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("an interactive session kept serving after its program exited")
	}
}

func TestCtlMakesPathsAbsolute(t *testing.T) {
	wd, _ := os.Getwd()
	for _, c := range []struct {
		op   string
		args []string
		key  string
	}{
		{"shot", []string{"a.png"}, "path"},
		{"export", []string{"tape", "out/a.tape"}, "path"},
	} {
		m, err := buildRequest(c.op, c.args)
		if err != nil {
			t.Fatal(err)
		}
		p, _ := m[c.key].(string)
		if !filepath.IsAbs(p) || !strings.HasPrefix(p, wd) {
			t.Errorf("%s path = %q, want absolute under %s", c.op, p, wd)
		}
	}
}

func TestPrintScreenWithoutLines(t *testing.T) {
	var buf bytes.Buffer
	printResult(&buf, "screen", json.RawMessage(`{"rev":0,"lines":null}`)) // must not panic
}

// The note about images goes beside the screen's text, not into it.
func TestScreenNotesImages(t *testing.T) {
	for raw, want := range map[string]string{
		`{"rev":1,"lines":["x"],"images":2}`: "2 images on screen are not in this text; see them with: ntrecord ctl shot",
		`{"rev":1,"lines":["x"],"images":1}`: "1 image on screen is not in this text; see it with: ntrecord ctl shot",
		`{"rev":1,"lines":["x"]}`:            "",
	} {
		var out, notes bytes.Buffer
		printResult(&out, "screen", json.RawMessage(raw))
		noteImages(&notes, json.RawMessage(raw))
		if out.String() != "x\n" || strings.TrimSpace(notes.String()) != want {
			t.Errorf("%s: printed %q, noted %q, want note %q", raw, out.String(), notes.String(), want)
		}
	}
}

func TestCtlRevAndFrames(t *testing.T) {
	m, err := buildRequest("screen", []string{"--rev", "4", "--cells"})
	if err != nil || m["rev"] != 4 || m["cells"] != true {
		t.Fatalf("screen --rev: %v %v", m, err)
	}
	m, err = buildRequest("events", []string{"--since", "2", "--frames"})
	if err != nil || m["since"] != 2 || m["frames"] != true {
		t.Fatalf("events --frames: %v %v", m, err)
	}
}

func TestCtlEventsRefusedExitsNonZero(t *testing.T) {
	lr := startLive(t, nil, `cat`)
	if _, err := ctl(t, lr, "events", "--since", "100"); exitCodeOf(err) != 2 {
		t.Fatalf("ctl events refused: err = %v", err)
	}
	stopLive(t, lr)
}

func TestCtlResize(t *testing.T) {
	m, err := buildRequest("resize", []string{"30", "6"})
	if err != nil || m["cols"] != 30 || m["rows"] != 6 {
		t.Fatalf("resize 30 6: %v %v", m, err)
	}
	if _, err := buildRequest("resize", []string{"30"}); exitCodeOf(err) != 2 {
		t.Fatalf("resize with one number: %v", err)
	}
}

type sizes chan [2]int

func (s sizes) Resize(cols, rows int) error { s <- [2]int{cols, rows}; return nil }

func TestFollowTerminalSize(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Skip("no pty:", err)
	}
	defer master.Close()
	defer slave.Close()
	winch := make(chan os.Signal)
	done := make(chan struct{})
	s := make(sizes)
	finished := make(chan struct{})
	go func() { followSize(done, int(slave.Fd()), s, winch); close(finished) }()
	for _, want := range [][2]int{{50, 12}, {70, 20}} {
		pty.Setsize(master, &pty.Winsize{Cols: uint16(want[0]), Rows: uint16(want[1])})
		winch <- syscall.SIGWINCH
		select {
		case got := <-s:
			if got != want {
				t.Fatalf("resized to %v, want %v", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no resize after SIGWINCH")
		}
	}
	close(done)
	<-finished
}

func TestCtlScrollback(t *testing.T) {
	m, err := buildRequest("scrollback", []string{"--from", "5", "--count", "10", "--cells"})
	if err != nil || m["from"] != 5 || m["count"] != 10 || m["cells"] != true {
		t.Fatalf("scrollback flags: %v %v", m, err)
	}
	var buf bytes.Buffer
	printResult(&buf, "scrollback", json.RawMessage(`{"total":2,"from":0,"lines":["a","b"]}`))
	if buf.String() != "a\nb\n" {
		t.Fatalf("printed %q", buf.String())
	}
}

// ctl --info started before the session is up waits for it, rather than
// failing: "ntrecord live ... &" followed at once by ctl is the usual script.
func TestCtlInfoWaitsForSession(t *testing.T) {
	sd := shortDir(t)
	info := filepath.Join(sd, "info.json")
	got := make(chan error, 1)
	var out bytes.Buffer
	go func() {
		got <- run([]string{"ctl", "--info", info, "wait", "--text", "up", "--timeout", "5s"}, &out, &bytes.Buffer{})
	}()
	time.Sleep(300 * time.Millisecond)
	done := make(chan error, 1)
	go func() {
		done <- run([]string{"live", "--info", info, "--dir", filepath.Join(t.TempDir(), "s"), "--socket", filepath.Join(sd, "s.sock"),
			"--", "/bin/sh", "-c", "echo up; sleep 30"}, &bytes.Buffer{}, &bytes.Buffer{})
	}()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("ctl before the session: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("ctl never connected")
	}
	run([]string{"ctl", "--info", info, "stop"}, &bytes.Buffer{}, &bytes.Buffer{})
	<-done
}

func TestCtlSettleFlag(t *testing.T) {
	for _, op := range []struct {
		name string
		args []string
	}{{"key", []string{"--settle", "0s", "Down"}}, {"type", []string{"--settle", "0s", "hi"}}, {"paste", []string{"--settle", "0s", "hi"}}, {"resize", []string{"--settle", "0s", "30", "6"}}} {
		m, err := buildRequest(op.name, op.args)
		if err != nil || m["settle"] != "0s" {
			t.Errorf("%s --settle: %v %v", op.name, m, err)
		}
	}
}

func TestParseLinger(t *testing.T) {
	cases := []struct {
		in   string
		exit bool
		d    time.Duration
		bad  bool
	}{
		{"30s", true, 30 * time.Second, false},
		{"0", true, 0, false},
		{"0s", true, 0, false},
		{"forever", false, 0, false},
		{"soon", false, 0, true},
		{"-1s", false, 0, true},
	}
	for _, c := range cases {
		exit, d, err := parseLinger(c.in)
		if (err != nil) != c.bad || (!c.bad && (exit != c.exit || d != c.d)) {
			t.Errorf("parseLinger(%q) = %v, %s, %v", c.in, exit, d, err)
		}
	}
}

// By default (and with a --linger) live ends a while after its program does,
// so a client that started it in the background isn't left waiting on it.
func TestLiveEndsAfterLinger(t *testing.T) {
	lr := startLive(t, []string{"--linger", "300ms"}, `echo bye`)
	select {
	case err := <-lr.done:
		if err != nil {
			t.Fatalf("live returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("live still running after its program exited and the linger ended")
	}
	if !strings.Contains(lr.out.String(), "exit: 0") {
		t.Errorf("output:\n%s", lr.out.String())
	}
}

func TestLiveLingerForeverKeepsServing(t *testing.T) {
	lr := startLive(t, []string{"--linger", "forever"}, `echo bye`)
	mustCtl(t, lr, "wait", "--exit", "--timeout", "5s")
	time.Sleep(500 * time.Millisecond)
	if out := mustCtl(t, lr, "screen"); !strings.Contains(out, "bye") {
		t.Fatalf("screen after exit:\n%s", out)
	}
	mustCtl(t, lr, "stop")
	select {
	case <-lr.done:
	case <-time.After(10 * time.Second):
		t.Fatal("live still running after stop")
	}
}

func TestLiveRejectsBadLinger(t *testing.T) {
	err := run([]string{"live", "--linger", "soon", "--", "/bin/true"}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "linger") {
		t.Errorf("err = %v", err)
	}
}

// Agents reached the live workflow only through skill show; -h shows it.
func TestUsageShowsLiveWorkflowAndSkill(t *testing.T) {
	var out bytes.Buffer
	run(nil, &out, &bytes.Buffer{})
	for _, want := range []string{"ntrecord ctl --info", "wait --text", "ntrecord skill show"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("usage lacks %q:\n%s", want, out.String())
		}
	}
}

// A program's flag put before -- is the most common slip: say where it goes.
func TestLiveUnknownFlagSaysProgramFlagsGoAfterDashes(t *testing.T) {
	_, _, err := runCLI(t, "live", "--tty", "--", "true")
	if err == nil || !strings.Contains(err.Error(), "after --") || !strings.Contains(err.Error(), "-tty") {
		t.Fatalf("err = %v", err)
	}
}
