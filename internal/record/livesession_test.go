package record

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nimbleterminal.dev/ntrecord/asciicast"
	"nimbleterminal.dev/ntrecord/internal/tape"
	"nimbleterminal.dev/ntrecord/render"
)

func startTestSession(t *testing.T, script string) (*Session, string) {
	t.Helper()
	c := tape.DefaultConfig()
	c.Cols, c.Rows = 40, 8
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	s, err := StartSession(ctx, SessionOptions{Config: c, Command: []string{"/bin/sh", "-c", script}, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Stop(0) })
	return s, dir
}

func screenText(t *testing.T, s *Session) string {
	t.Helper()
	var text string
	if err := s.View(func(r *render.Renderer, _ uint64) error {
		var e error
		text, e = r.Text("Screen")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	return text
}

func eventually(t *testing.T, d time.Duration, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestSessionRevOnlyOnVisibleChange(t *testing.T) {
	s, _ := startTestSession(t, `printf a; sleep 0.3; i=0; while [ $i -lt 50 ]; do printf '\033[Ha'; i=$((i+1)); done; sleep 0.3; printf b; sleep 10`)
	eventually(t, 5*time.Second, func() bool { return strings.Contains(screenText(t, s), "ab") }, "ab on screen")
	time.Sleep(200 * time.Millisecond)
	if got := s.Rev(); got != 2 {
		t.Fatalf("rev = %d, want 2 (a, then b; identical redraws don't count)", got)
	}
}

func TestSessionSendAndView(t *testing.T) {
	s, _ := startTestSession(t, `cat`)
	if err := s.Send([]byte("hello\r")); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, func() bool { return strings.Contains(screenText(t, s), "hello") }, "echoed input")
}

func TestSessionEncodeKey(t *testing.T) {
	s, _ := startTestSession(t, `cat -v`)
	if err := s.Encode(func(r *render.Renderer) ([]byte, error) { return r.Key("Escape") }); err != nil {
		t.Fatal(err)
	}
	s.Send([]byte("\r"))
	eventually(t, 5*time.Second, func() bool { return strings.Contains(screenText(t, s), "^[") }, "escape shown by cat -v")
}

func TestSessionCastHasInputAndMarker(t *testing.T) {
	s, dir := startTestSession(t, `cat`)
	s.Send([]byte("hi\r"))
	if err := s.Mark("task 1"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, func() bool { return strings.Contains(screenText(t, s), "hi") }, "echo")
	s.Stop(0)
	data, err := os.ReadFile(filepath.Join(dir, "session.cast"))
	if err != nil {
		t.Fatal(err)
	}
	rd, err := asciicast.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var sawInput, sawMark bool
	for {
		e, err := rd.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		sawInput = sawInput || (e.Code == "i" && e.Data == "hi\r")
		sawMark = sawMark || (e.Code == "m" && e.Data == "task 1")
	}
	if !sawInput || !sawMark {
		t.Fatalf("input=%v marker=%v", sawInput, sawMark)
	}
}

func TestSessionStopReturnsExit(t *testing.T) {
	s, _ := startTestSession(t, `exit 3`)
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done not closed after exit")
	}
	if err := s.Stop(0); err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("Stop = %v", err)
	}
}

func TestSessionExitEvent(t *testing.T) {
	s, _ := startTestSession(t, `sleep 0.2; exit 0`)
	ch, cancel := s.Subscribe()
	defer cancel()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatal("subscription closed")
			}
			if e.Kind == "exit" {
				return
			}
		case <-deadline:
			t.Fatal("no exit event")
		}
	}
}

func TestSessionFloodKeepsDraining(t *testing.T) {
	s, _ := startTestSession(t, `head -c 20000000 /dev/zero | tr '\0' x; printf '\nEND'; sleep 10`)
	eventually(t, 20*time.Second, func() bool { return strings.Contains(screenText(t, s), "END") }, "END after a 20 MB flood")
}

func TestSessionSlowSubscriberDropped(t *testing.T) {
	s, _ := startTestSession(t, `i=0; while :; do printf "\r%d" $i; i=$((i+1)); sleep 0.002; done`)
	ch, cancel := s.Subscribe()
	defer cancel()
	// Never read, while more changes come than the buffer holds.
	eventually(t, 20*time.Second, func() bool { return s.Rev() > 2*subscriberBuffer }, "more changes than a subscriber may fall behind")
	for n := 0; ; n++ {
		if _, ok := <-ch; !ok {
			break
		}
		if n == subscriberBuffer {
			t.Fatal("slow subscriber was not dropped")
		}
	}
	rev := s.Rev()
	eventually(t, 5*time.Second, func() bool { return s.Rev() > rev }, "a change after the subscriber was dropped")
}

func TestSessionViewDuringAndAfterStop(t *testing.T) {
	s, _ := startTestSession(t, `while true; do printf x; sleep 0.001; done`)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				s.View(func(r *render.Renderer, _ uint64) error { _, e := r.Text("Screen"); return e })
			}
		}
	}()
	time.Sleep(50 * time.Millisecond)
	s.Stop(0)
	close(stop)
	<-done
	err := s.View(func(r *render.Renderer, _ uint64) error { return nil })
	if !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("View after Stop = %v, want ErrSessionEnded", err)
	}
	if err := s.Encode(func(r *render.Renderer) ([]byte, error) { return []byte("x"), nil }); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("Encode after Stop = %v", err)
	}
}
