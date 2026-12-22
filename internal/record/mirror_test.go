package record

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nimbleterminal.dev/ntrecord/internal/tape"
)

// stalledTerminal blocks every write until released, as a terminal paused
// with Ctrl-S does.
type stalledTerminal struct {
	release chan struct{}
	mu      sync.Mutex
	got     strings.Builder
}

func (w *stalledTerminal) Write(b []byte) (int, error) {
	<-w.release
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.got.Write(b)
}

func (w *stalledTerminal) text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.got.String()
}

func startMirrored(t *testing.T, script string) (*Session, *stalledTerminal) {
	t.Helper()
	c := tape.DefaultConfig()
	c.Cols, c.Rows = 40, 8
	in, inw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inw.Close(); in.Close() })
	term := &stalledTerminal{release: make(chan struct{})}
	s, err := StartSession(context.Background(), SessionOptions{Config: c, Command: []string{"/bin/sh", "-c", script}, Dir: t.TempDir(), Input: in, Output: term})
	if err != nil {
		t.Fatal(err)
	}
	return s, term
}

func TestStalledTerminalDoesNotFreezeTheSession(t *testing.T) {
	s, term := startMirrored(t, `printf hello; sleep 60`)
	defer close(term.release)
	read := make(chan bool, 1)
	go func() {
		for i := 0; i < 200; i++ {
			if strings.Contains(strings.Join(s.Latest().State.Lines, "\n"), "hello") {
				read <- true
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		read <- false
	}()
	select {
	case ok := <-read:
		if !ok {
			t.Error("the screen never showed the output")
		}
	case <-time.After(6 * time.Second):
		t.Error("reading the screen is blocked")
	}
	stopped := make(chan struct{})
	go func() { s.Stop(0); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(15 * time.Second):
		t.Error("Stop is blocked")
	}
}

func TestStopStillFlushesTheTerminal(t *testing.T) {
	s, term := startMirrored(t, `i=0; while [ $i -lt 200 ]; do echo line $i; i=$((i+1)); done; echo last`)
	go func() { time.Sleep(500 * time.Millisecond); close(term.release) }()
	<-s.Done()
	s.Stop(0)
	if !strings.Contains(term.text(), "last") {
		t.Fatalf("the terminal is missing the end of the output: %q", term.text())
	}
}

// On Linux a background job keeps the PTY open after the program exits.
func TestExitSeenWithABackgroundJobLeft(t *testing.T) {
	s, _ := startTestSession(t, `sleep 20 & echo bye`)
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the program's exit is hidden by its background job")
	}
	if got := screenText(t, s); !strings.Contains(got, "bye") {
		t.Fatalf("screen = %q", got)
	}
}

// The same with a job that never stops writing.
func TestExitSeenWithANoisyBackgroundJobLeft(t *testing.T) {
	s, _ := startTestSession(t, `(trap '' HUP; while :; do echo noise || sleep 0.1; done) & sleep 0.3; exit 3`)
	sid := s.prog.cmd.Process.Pid
	t.Cleanup(func() { endSession(sid, syscall.SIGKILL) })
	select {
	case <-s.Done():
	case <-time.After(8 * time.Second):
		t.Fatal("the program's exit is hidden by its background job")
	}
	if s.ExitErr() == nil {
		t.Fatal("exit status lost")
	}
	if s.ptyHeld { // Linux: the job still has the terminal, so Stop hangs it up
		s.Stop(0)
		eventually(t, 3*time.Second, func() bool { return len(sessionMembers(sid)) == 0 }, "the background job to end")
	}
}

// A stalled terminal does not hide the program's exit, and gets the rest of
// the output, in order, when it goes on.
func TestExitSeenWithAStalledTerminal(t *testing.T) {
	// A line at a time, so that they are more than the queue to the terminal holds.
	s, term := startMirrored(t, `i=0; while [ $i -lt 100 ]; do echo line $i; i=$((i+1)); sleep 0.01; done; echo last`)
	released := false
	release := func() {
		if !released {
			released = true
			close(term.release)
		}
	}
	defer func() { release(); s.Stop(0) }()
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the program's exit is hidden by the stalled terminal")
	}
	if got := screenText(t, s); !strings.Contains(got, "last") {
		t.Fatalf("screen = %q", got)
	}
	release()
	select {
	case <-s.mirrorDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the terminal never got the rest")
	}
	var want strings.Builder
	for i := range 100 {
		fmt.Fprintf(&want, "line %d\r\n", i)
	}
	want.WriteString("last\r\n")
	if got := term.text(); got != want.String() {
		t.Fatalf("the terminal got %q", got)
	}
}
