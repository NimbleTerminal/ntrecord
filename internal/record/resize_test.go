package record

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionResize(t *testing.T) {
	s, dir := startTestSession(t, `trap 'stty size' WINCH; echo ready; while :; do sleep 0.05; done`)
	eventually(t, 5*time.Second, func() bool { return strings.Contains(screenText(t, s), "ready") }, "ready")
	before := s.Rev()
	if err := s.Resize(30, 6); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, func() bool { return strings.Contains(screenText(t, s), "6 30") }, "the program to see 6 rows and 30 columns")
	if st := s.Latest().State; st.Cols != 30 || st.Rows != 6 || s.Rev() <= before {
		t.Fatalf("after resize: %dx%d at rev %d (was %d)", st.Cols, st.Rows, s.Rev(), before)
	}
	if err := s.Resize(0, 6); err == nil {
		t.Fatal("Resize(0, 6) succeeded")
	}
	s.Stop(0)
	cast, _ := os.ReadFile(filepath.Join(dir, "session.cast"))
	if !strings.Contains(string(cast), `"r","30x6"]`) {
		t.Fatalf("the cast lacks the resize:\n%s", cast)
	}
	if err := s.Resize(40, 8); err == nil {
		t.Fatal("Resize after Stop succeeded")
	}
}
