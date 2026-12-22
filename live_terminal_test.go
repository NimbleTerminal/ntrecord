package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// slowTerminal takes rate bytes a second.
type slowTerminal struct {
	bytes.Buffer
	rate int
}

func (w *slowTerminal) Write(b []byte) (int, error) {
	time.Sleep(time.Duration(len(b)) * time.Second / time.Duration(w.rate))
	return w.Buffer.Write(b)
}

// A program that ends by itself has all its output shown, however slow the
// person's terminal is.
func TestInteractiveShowsAllTheOutputOnASlowTerminal(t *testing.T) {
	term := &slowTerminal{rate: 40_000}
	err := run([]string{"live", "--interactive", "--socket", filepath.Join(shortDir(t), "s.sock"), "--dir", t.TempDir(), "--",
		"/bin/sh", "-c", `i=0; while [ $i -lt 12000 ]; do echo "line $i"; i=$((i+1)); done; echo THE-END`}, term, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if s := term.String(); !strings.HasSuffix(s, "THE-END\r\n") {
		t.Fatalf("the terminal got %d bytes, ending %q", len(s), s[max(0, len(s)-40):])
	}
}

// SIGTERM ends a session whose terminal has stopped taking output.
func TestInteractiveEndsOnSIGTERMWithAStalledTerminal(t *testing.T) {
	detachBinary(t)
	sd := shortDir(t)
	info := filepath.Join(sd, "info.json")
	dir := t.TempDir()
	cmd := exec.Command(builtBin, "live", "--interactive", "--info", info, "--socket", filepath.Join(sd, "s.sock"), "--dir", dir, "--",
		"/bin/sh", "-c", `while :; do echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; done`)
	term, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24}) // never read
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	defer func() { cmd.Process.Kill(); <-exited }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(info); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the session never got ready")
		}
	}
	time.Sleep(time.Second) // the terminal fills up
	cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(12 * time.Second):
		t.Fatal("SIGTERM did not end the session")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "session.json")); !strings.Contains(string(b), `"end"`) {
		t.Fatalf("the recording was not finished: %s", b)
	}
}

// stalledTerminal takes nothing until it is released.
type stalledTerminal struct{ release chan struct{} }

func (w stalledTerminal) Write(b []byte) (int, error) { <-w.release; return len(b), nil }

// Socket clients are served, and can stop the session, even if the person's
// terminal is stalled from the start, before it was told where the socket is.
func TestInteractiveServesWithAStalledTerminal(t *testing.T) {
	sock := filepath.Join(shortDir(t), "s.sock")
	term := stalledTerminal{make(chan struct{})}
	defer close(term.release)
	done := make(chan error, 1)
	go func() {
		done <- run([]string{"live", "--interactive", "--socket", sock, "--dir", t.TempDir(), "--", "/bin/sh", "-c", "sleep 30"}, term, term)
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no socket")
		}
	}
	defer func(d time.Duration) { ctlAnswer = d }(ctlAnswer)
	ctlAnswer = 3 * time.Second
	var out bytes.Buffer
	if err := run([]string{"ctl", "--socket", sock, "stop"}, &out, &out); err != nil {
		t.Errorf("stop: %v", err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the session waits for its terminal after a stop")
	}
}
