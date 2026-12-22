package live

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"nimbleterminal.dev/ntrecord/internal/record"
	"nimbleterminal.dev/ntrecord/internal/tape"
)

type harness struct {
	t      *testing.T
	sv     *Server
	s      *record.Session
	socket string
	dir    string
}

func startServer(t *testing.T, script string, interactive bool) *harness {
	t.Helper()
	return startServerWith(t, script, interactive, ServerOptions{})
}

func startServerWith(t *testing.T, script string, interactive bool, opt ServerOptions) *harness {
	t.Helper()
	sockDir, err := os.MkdirTemp("", "ntl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	dir := t.TempDir()
	c := tape.DefaultConfig()
	c.Cols, c.Rows = 40, 8
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	o := record.SessionOptions{Config: c, Command: []string{"/bin/sh", "-c", script}, Dir: dir}
	if interactive {
		pr, pw, _ := os.Pipe()
		t.Cleanup(func() { pw.Close() })
		o.Input, o.Output = pr, &strings.Builder{}
	}
	s, err := record.StartSession(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(sockDir, "s.sock")
	opt.SessionID, opt.Program = "test", o.Command
	sv, err := Listen(sock, s, dir, opt)
	if err != nil {
		t.Fatal(err)
	}
	go sv.Serve(ctx)
	t.Cleanup(func() { sv.Close(); s.Stop(0) })
	return &harness{t: t, sv: sv, s: s, socket: sock, dir: dir}
}

// Close may come from another goroutine while Serve is starting (the race
// detector is what notices if the two are not ordered). Whichever is first,
// Serve returns and the socket is gone.
func TestCloseWhileServeStarts(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	for i := range 50 {
		sock := fmt.Sprintf("%s.%d", h.socket, i)
		sv, err := Listen(sock, h.s, t.TempDir(), ServerOptions{})
		if err != nil {
			t.Fatal(err)
		}
		served := make(chan error, 1)
		go func() { served <- sv.Serve(context.Background()) }()
		if err := sv.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		select {
		case err := <-served:
			if err != nil {
				t.Fatalf("Serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Serve did not return after Close")
		}
		if _, err := os.Lstat(sock); !os.IsNotExist(err) {
			t.Fatalf("the socket is still there: %v", err)
		}
	}
}

type client struct {
	t    *testing.T
	conn net.Conn
	rd   *bufio.Reader
	id   int
}

func (h *harness) dial() *client {
	h.t.Helper()
	c, err := net.Dial("unix", h.socket)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { c.Close() })
	return &client{t: h.t, conn: c, rd: bufio.NewReader(c)}
}

// call sends op with args and returns the decoded response.
func (c *client) call(op string, args map[string]any) Response {
	c.t.Helper()
	c.id++
	m := map[string]any{"id": c.id, "op": op}
	for k, v := range args {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	if _, err := c.conn.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
	c.conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	line, err := c.rd.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("%s: %v", op, err)
	}
	var r Response
	if err := json.Unmarshal(line, &r); err != nil {
		c.t.Fatal(err)
	}
	return r
}

func (c *client) ok(op string, args map[string]any) map[string]any {
	c.t.Helper()
	r := c.call(op, args)
	if !r.OK {
		c.t.Fatalf("%s: %+v", op, r.Error)
	}
	m, _ := r.Result.(map[string]any)
	return m
}

func lines(m map[string]any) string {
	var out []string
	for _, l := range m["lines"].([]any) {
		out = append(out, l.(string))
	}
	return strings.Join(out, "\n")
}

func TestHello(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	m := h.dial().ok("hello", nil)
	if m["protocol"] != Protocol || m["cols"] != float64(40) || m["session"] != "test" {
		t.Fatalf("hello = %v", m)
	}
}

func TestScreenAndCells(t *testing.T) {
	h := startServer(t, `printf '\033[1mBOLD\033[0m plain'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "plain", "timeout": "5s"})
	m := c.ok("screen", map[string]any{"cells": true})
	if !strings.HasPrefix(lines(m), "BOLD plain") || m["runs"] == nil {
		t.Fatalf("screen = %v", m)
	}
}

func TestKeyTypePasteReachProgram(t *testing.T) {
	h := startServer(t, `cat -v`, false)
	c := h.dial()
	c.ok("type", map[string]any{"text": "abc"})
	c.ok("key", map[string]any{"keys": []string{"Escape", "Enter"}})
	c.ok("paste", map[string]any{"text": "pasted"})
	c.ok("key", map[string]any{"keys": []string{"Enter"}})
	m := c.ok("wait", map[string]any{"text": `abc\^\[`, "timeout": "5s"})
	if m["rev"] == nil {
		t.Fatalf("wait = %v", m)
	}
	c.ok("wait", map[string]any{"text": "pasted", "timeout": "5s"})
}

func TestUnknownKey(t *testing.T) {
	h := startServer(t, `cat`, false)
	r := h.dial().call("key", map[string]any{"keys": []string{"NotAKey"}})
	if r.OK || r.Error.Code != CodeUnknownKey {
		t.Fatalf("response = %+v", r)
	}
}

func TestBadRequests(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := h.dial()
	if r := c.call("frobnicate", nil); r.OK || r.Error.Code != CodeBadRequest {
		t.Fatalf("unknown op = %+v", r)
	}
	if r := c.call("type", map[string]any{"bogus": 1}); r.OK || r.Error.Code != CodeBadRequest {
		t.Fatalf("unknown field = %+v", r)
	}
	if r := c.call("wait", map[string]any{"text": "(", "timeout": "1s"}); r.OK || r.Error.Code != CodeBadRequest {
		t.Fatalf("bad regexp = %+v", r)
	}
}

func TestWaitTextNow(t *testing.T) {
	h := startServer(t, `printf ready; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "ready", "timeout": "5s"})
	start := time.Now()
	c.ok("wait", map[string]any{"text": "ready", "timeout": "5s"})
	if time.Since(start) > time.Second {
		t.Fatal("waiting for text already on screen did not return at once")
	}
}

func TestWaitTextLater(t *testing.T) {
	h := startServer(t, `sleep 0.5; printf later; sleep 30`, false)
	m := h.dial().ok("wait", map[string]any{"text": "lat.r", "timeout": "5s"})
	if m["matched"] != "later" {
		t.Fatalf("wait = %v", m)
	}
}

func TestWaitTimeoutMessage(t *testing.T) {
	h := startServer(t, `printf 'on screen'; sleep 30`, false)
	r := h.dial().call("wait", map[string]any{"text": "NEVER", "timeout": "300ms"})
	if r.OK || r.Error.Code != CodeTimeout || !strings.Contains(r.Error.Message, "NEVER") || !strings.Contains(r.Error.Message, "on screen") {
		t.Fatalf("response = %+v", r)
	}
}

func TestWaitStableWithSpinner(t *testing.T) {
	// Redraws the same frame forever: output never stops, the screen doesn't change.
	h := startServer(t, `while true; do printf '\033[Hspin'; sleep 0.01; done`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "spin", "timeout": "5s"})
	start := time.Now()
	c.ok("wait", map[string]any{"stable": "200ms", "timeout": "5s"})
	if d := time.Since(start); d < 150*time.Millisecond || d > 2*time.Second {
		t.Fatalf("stable took %v", d)
	}
}

func TestWaitStableNeverChanges(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	start := time.Now()
	h.dial().ok("wait", map[string]any{"stable": "200ms", "timeout": "5s"})
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("stable took %v", d)
	}
}

func TestWaitExitedWhilePending(t *testing.T) {
	h := startServer(t, `printf bye; sleep 0.3; exit 4`, false)
	r := h.dial().call("wait", map[string]any{"text": "NEVER", "timeout": "10s"})
	if r.OK || r.Error.Code != CodeExited || !strings.Contains(r.Error.Message, "4") {
		t.Fatalf("response = %+v", r)
	}
}

func TestWaitExit(t *testing.T) {
	h := startServer(t, `sleep 0.2; exit 5`, false)
	m := h.dial().ok("wait", map[string]any{"exit": true, "timeout": "5s"})
	if m["exit"] != float64(5) {
		t.Fatalf("wait exit = %v", m)
	}
}

func TestDiffSinceAndExpired(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := h.dial()
	start := c.ok("screen", nil)["rev"].(float64)
	c.ok("type", map[string]any{"text": "one"})
	c.ok("wait", map[string]any{"text": "one", "timeout": "5s"})
	d := c.ok("diff", map[string]any{"since": start})
	if ch, _ := d["changed"].(map[string]any); ch["0"] != "one" {
		t.Fatalf("diff = %v", d)
	}
	r := c.call("diff", map[string]any{"since": 999999})
	if r.OK || r.Error.Code != CodeBadRequest {
		t.Fatalf("future rev = %+v", r)
	}
}

func TestDiffExpiredRev(t *testing.T) {
	h := startServer(t, `i=0; while [ $i -lt 300 ]; do printf '\r%d ' $i; i=$((i+1)); sleep 0.002; done; echo done; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "done", "timeout": "20s"})
	if cur := c.ok("screen", nil)["rev"].(float64); cur < 260 {
		t.Skipf("only %v revisions; expiry needs more than 256", cur)
	}
	if d := c.ok("diff", map[string]any{"since": 1}); d["full"] != true {
		t.Fatalf("expired rev = %v", d)
	}
	if r := c.call("screen", map[string]any{"rev": 1}); r.OK || r.Error.Code != CodeRevExpired {
		t.Fatalf("expired screen = %+v", r)
	}
}

func TestTwoClientsWaitAndType(t *testing.T) {
	h := startServer(t, `cat`, false)
	a, b := h.dial(), h.dial()
	done := make(chan Response, 1)
	go func() { done <- a.call("wait", map[string]any{"text": "XYZ", "timeout": "10s"}) }()
	time.Sleep(200 * time.Millisecond)
	b.ok("type", map[string]any{"text": "XYZ"})
	select {
	case r := <-done:
		if !r.OK {
			t.Fatalf("wait = %+v", r)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("waiting client never saw the other client's input")
	}
}

func TestClientDisconnectMidWait(t *testing.T) {
	h := startServer(t, `cat`, false)
	before := runtime.NumGoroutine()
	for i := 0; i < 5; i++ {
		c := h.dial()
		b, _ := json.Marshal(map[string]any{"id": 1, "op": "wait", "text": "NEVER", "timeout": "30s"})
		c.conn.Write(append(b, '\n'))
		time.Sleep(50 * time.Millisecond)
		c.conn.Close()
	}
	time.Sleep(500 * time.Millisecond)
	h.dial().ok("type", map[string]any{"text": "still serving"})
	if after := runtime.NumGoroutine(); after > before+4 {
		t.Fatalf("goroutines %d -> %d: abandoned waits leaked", before, after)
	}
}

func TestReadOnlyInteractive(t *testing.T) {
	h := startServer(t, `sleep 30`, true)
	r := h.dial().call("type", map[string]any{"text": "x"})
	if r.OK || r.Error.Code != CodeReadOnly {
		t.Fatalf("response = %+v", r)
	}
	h.dial().ok("screen", nil)
}

func TestShotWritesPNG(t *testing.T) {
	h := startServer(t, `printf shot; sleep 30`, false)
	c := h.dial()
	p := filepath.Join(t.TempDir(), "s.png")
	c.ok("shot", map[string]any{"path": p})
	b, err := os.ReadFile(p)
	if err != nil || len(b) < 8 || string(b[1:4]) != "PNG" {
		t.Fatalf("png: %v %d bytes", err, len(b))
	}
}

func TestMarkAndImagesAndStatus(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	c := h.dial()
	c.ok("mark", map[string]any{"note": "task 1"})
	c.ok("images", nil)
	c.ok("status", nil)
	if r := c.call("mark", map[string]any{"note": ""}); r.OK {
		t.Fatal("empty mark accepted")
	}
}

func TestStopReturnsExitAndFinalizes(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := h.dial()
	c.ok("type", map[string]any{"text": "x"})
	c.ok("stop", nil)
	select {
	case <-h.s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("program still running after stop")
	}
	if fi, err := os.Stat(filepath.Join(h.dir, "session.cast")); err != nil || fi.Size() == 0 {
		t.Fatalf("cast: %v", err)
	}
}

func TestControlLogComplete(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := h.dial()
	c.ok("hello", nil)
	c.ok("type", map[string]any{"text": "logged"})
	c.call("wait", map[string]any{"text": "NEVER", "timeout": "100ms"})
	h.sv.Close()
	data, err := os.ReadFile(filepath.Join(h.dir, "control.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{`"op":"hello"`, `"op":"type"`, `"op":"wait"`, `"code":"timeout"`, `"screen_after":["logged"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("control log lacks %s:\n%s", want, text)
		}
	}
}

func TestEventsStream(t *testing.T) {
	h := startServer(t, `cat`, false)
	ev := h.dial()
	b, _ := json.Marshal(map[string]any{"id": 1, "op": "events"})
	ev.conn.Write(append(b, '\n'))
	h.dial().ok("type", map[string]any{"text": "e"})
	ev.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		line, err := ev.rd.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var e Event
		if json.Unmarshal(line, &e) == nil && e.Event == "rev" {
			return
		}
	}
}

// A wait whose subscription is dropped (it fell behind) must still see what
// changed meanwhile, including the final screen when no more output follows.
func TestWaitAfterDroppedSubscription(t *testing.T) {
	h := startServer(t, `sleep 0.3; printf target; sleep 30`, false)
	calls := 0
	h.sv.subscribe = func() (<-chan record.SessionEvent, func()) {
		calls++
		if calls == 1 {
			ch := make(chan record.SessionEvent)
			go func() { time.Sleep(800 * time.Millisecond); close(ch) }() // dropped; the "target" event is lost
			return ch, func() {}
		}
		return h.s.Subscribe()
	}
	start := time.Now()
	r := h.dial().call("wait", map[string]any{"text": "target", "timeout": "4s"})
	if !r.OK {
		t.Fatalf("wait missed the screen after a dropped subscription: %+v", r.Error)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("matched only after %v", time.Since(start))
	}
}

func TestRelativePathsRefused(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	c := h.dial()
	for _, op := range []struct {
		name string
		args map[string]any
	}{{"shot", map[string]any{"path": "a.png"}}, {"export", map[string]any{"format": "tape", "path": "a.tape"}}} {
		r := c.call(op.name, op.args)
		if r.OK || r.Error.Code != CodeBadRequest || !strings.Contains(r.Error.Message, "absolute") {
			t.Errorf("%s with a relative path: %+v", op.name, r)
		}
	}
}

func TestInputAfterExitIsExited(t *testing.T) {
	h := startServer(t, `exit 0`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"exit": true, "timeout": "5s"})
	for _, op := range []struct {
		name string
		args map[string]any
	}{{"type", map[string]any{"text": "x"}}, {"key", map[string]any{"keys": []string{"Enter"}}}, {"paste", map[string]any{"text": "p"}}} {
		r := c.call(op.name, op.args)
		if r.OK || r.Error.Code != CodeExited {
			t.Errorf("%s after exit: %+v", op.name, r)
		}
	}
}

// socketGone waits up to d for the server to remove its socket (it does on Close).
func socketGone(sock string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if _, err := os.Lstat(sock); os.IsNotExist(err) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// After the program exits, a lingering server still answers (the final
// screen, the exit), then closes on its own.
func TestLingerServesThenCloses(t *testing.T) {
	h := startServerWith(t, `echo bye`, false, ServerOptions{ExitWithProgram: true, Linger: 500 * time.Millisecond})
	c := h.dial()
	c.ok("wait", map[string]any{"exit": true, "timeout": "5s"})
	if got := lines(h.dial().ok("screen", nil)); !strings.Contains(got, "bye") {
		t.Fatalf("screen during the linger:\n%s", got)
	}
	if socketGone(h.socket, 200*time.Millisecond) {
		t.Fatal("closed before the linger ended")
	}
	if !socketGone(h.socket, 3*time.Second) {
		t.Fatal("still serving after the linger")
	}
}

// Without ExitWithProgram the server keeps serving after the program exits.
func TestNoExitWithProgramKeepsServing(t *testing.T) {
	h := startServer(t, `echo bye`, false)
	h.dial().ok("wait", map[string]any{"exit": true, "timeout": "5s"})
	if socketGone(h.socket, 700*time.Millisecond) {
		t.Fatal("closed after the program exited")
	}
	if !strings.Contains(lines(h.dial().ok("screen", nil)), "bye") {
		t.Fatal("screen after exit")
	}
}
