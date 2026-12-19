package record

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nimbleterminal.dev/ntrecord/internal/tape"
)

// stop --signal TERM must reach the program itself, not only its children.
func TestStopSignalReachesProgram(t *testing.T) {
	s, _ := startTestSession(t, `trap 'exit 7' TERM; echo ready; while :; do sleep 0.05; done`)
	eventually(t, 5*time.Second, func() bool { return strings.Contains(screenText(t, s), "ready") }, "ready")
	if err := s.Stop(syscall.SIGTERM); err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Fatalf("Stop(TERM) = %v; want the program's TERM handler to run (exit status 7)", err)
	}
}

// Recordings hold keystrokes, so the session directory and its files are private.
func TestSessionFilesPrivate(t *testing.T) {
	c := tape.DefaultConfig()
	c.Cols, c.Rows = 40, 8
	dir := filepath.Join(t.TempDir(), "new", "session")
	s, err := StartSession(context.Background(), SessionOptions{Config: c, Command: []string{"/bin/sh", "-c", "exit 0"}, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	s.Stop(0)
	for _, p := range []string{dir, filepath.Join(dir, "session.cast")} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		want := os.FileMode(0o600)
		if fi.IsDir() {
			want = 0o700
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
}

func TestSessionFilesPrivateWhenReused(t *testing.T) {
	c := tape.DefaultConfig()
	c.Cols, c.Rows = 40, 8
	dir := t.TempDir()
	cast := filepath.Join(dir, "session.cast")
	os.WriteFile(cast, []byte("old"), 0o644)
	s, err := StartSession(context.Background(), SessionOptions{Config: c, Command: []string{"/bin/sh", "-c", "exit 0"}, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	s.Stop(0)
	if fi, _ := os.Stat(cast); fi.Mode().Perm() != 0o600 {
		t.Fatalf("reused session.cast is %v", fi.Mode().Perm())
	}
}
