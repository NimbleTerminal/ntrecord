package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCtlTypesTextThatLooksLikeAFlag(t *testing.T) {
	for _, op := range []string{"type", "paste"} {
		m, err := buildRequest(op, []string{"--settle", "0s", "--", "--- a: 1", "--foo"})
		if err != nil || m["text"] != "--- a: 1 --foo" || m["settle"] != "0s" {
			t.Errorf("%s = %v, %v", op, m, err)
		}
	}
	if m, err := buildRequest("type", []string{"--", "--"}); err != nil || m["text"] != "--" {
		t.Errorf("type -- -- = %v, %v", m, err)
	}
	if m, err := buildRequest("key", []string{"-", "--", "+"}); err != nil || len(m["keys"].([]string)) != 2 {
		t.Errorf("key - -- + = %v, %v", m, err)
	}
	if _, err := buildRequest("type", []string{"--foo"}); err == nil || !strings.Contains(err.Error(), "after --") {
		t.Errorf("type --foo = %v, want a pointer to --", err)
	}
}

func TestCtlRefusesWhatItWouldIgnore(t *testing.T) {
	for _, args := range [][]string{
		{"wait", "--text", "x", "--timeot", "1s"},
		{"screen", "--timeout", "1s"},
		{"screen", "--json"},
		{"screen", "extra"},
		{"wait", "--exit", "-timeout", "1s"},
		{"stop", "TERM"},
		{"screen", "--cells=yes"},
		{"resize", "80", "24", "3"},
	} {
		if m, err := buildRequest(args[0], args[1:]); err == nil {
			t.Errorf("%v was accepted as %v", args, m)
		} else if exitCodeOf(err) != 2 {
			t.Errorf("%v: exit %d, want 2", args, exitCodeOf(err))
		}
	}
	if m, err := buildRequest("screen", []string{"--cells=false"}); err != nil || m["cells"] != nil {
		t.Errorf("--cells=false = %v, %v", m, err)
	}
	if _, err := buildRequest("nosuch", []string{"--x"}); err == nil || !strings.Contains(err.Error(), "unknown op") {
		t.Errorf("nosuch = %v", err)
	}
}

// A socket that takes connections and never answers is some other program's.
func TestCtlGivesUpOnASilentSocket(t *testing.T) {
	sock := filepath.Join(shortDir(t), "x.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	prev := ctlAnswer
	ctlAnswer = 300 * time.Millisecond
	defer func() { ctlAnswer = prev }()
	for _, op := range []string{"screen", "events"} {
		got := make(chan error, 1)
		go func() {
			got <- run([]string{"ctl", "--socket", sock, op}, &strings.Builder{}, &strings.Builder{})
		}()
		select {
		case err := <-got:
			if err == nil || !strings.Contains(err.Error(), "no answer from "+sock) || exitCodeOf(err) != 1 {
				t.Fatalf("%s: err = %v (exit %d)", op, err, exitCodeOf(err))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("ctl %s hangs", op)
		}
	}
}

// The limit is on top of the time the request itself asks for.
func TestCtlAnswerLimitAllowsLongRequests(t *testing.T) {
	prev := ctlAnswer
	ctlAnswer = 400 * time.Millisecond
	defer func() { ctlAnswer = prev }()
	lr := startLive(t, nil, "cat")
	defer func() { ctlAnswer = prev; stopLive(t, lr) }()
	if out, err := ctl(t, lr, "wait", "--text", "never", "--timeout", "1200ms"); exitCodeOf(err) != 3 {
		t.Errorf("wait = %q, %v; want exit 3", out, err)
	}
	mustCtl(t, lr, "type", "--interval", "100ms", "--settle", "0s", "abcdefghij")
	mustCtl(t, lr, "key", "--interval", "100ms", "--repeat", "5", "--settle", "0s", "a", "b")
}

// A session that ends removes its --info file, but not a newer session's.
func TestLiveLeavesANewerInfoFile(t *testing.T) {
	old := startLive(t, nil, "cat")
	newer := []byte(`{"socket":"/elsewhere.sock","pid":1,"dir":"/d","session":"newer"}`)
	c := *old
	c.info = filepath.Join(shortDir(t), "copy.json")
	data, err := os.ReadFile(old.info)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(c.info, data, 0o600)
	if err := os.WriteFile(old.info, newer, 0o600); err != nil {
		t.Fatal(err)
	}
	stopLive(t, &c)
	if got, err := os.ReadFile(old.info); err != nil || string(got) != string(newer) {
		t.Fatalf("the newer session's info file: %q, %v", got, err)
	}
}

func TestCtlWaitAfter(t *testing.T) {
	m, err := buildRequest("wait", []string{"--text", "x", "--after", "7"})
	if err != nil || m["after"] != 7 {
		t.Fatalf("wait --after = %v, %v", m, err)
	}
	if d := requestTime(map[string]any{"op": "wait", "timeout": "0s"}); d != 0 {
		t.Fatalf("a wait that looks once takes %v", d)
	}
}

// A program ended by a signal says so everywhere ctl and live report it.
func TestSignalDeathIsReported(t *testing.T) {
	lr := startLive(t, nil, "sleep 0.3; kill -KILL $$")
	if out := mustCtl(t, lr, "wait", "--exit"); out != "exited 137 (signal KILL)\n" {
		t.Errorf("wait --exit = %q", out)
	}
	if out := mustCtl(t, lr, "stop"); !strings.Contains(out, `"exit":137`) || !strings.Contains(out, `"signal":"KILL"`) || strings.Contains(out, "stopped") {
		t.Errorf("stop = %s", out)
	}
	<-lr.done
	if data, _ := os.ReadFile(filepath.Join(lr.dir, "session.json")); !strings.Contains(string(data), `"signal": "KILL"`) {
		t.Errorf("session.json = %s", data)
	}
}
