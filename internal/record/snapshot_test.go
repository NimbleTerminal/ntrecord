package record

import (
	"strings"
	"testing"
	"time"
)

// Every revision's screen is kept as made, not as it looks when someone asks.
func TestSnapshotPerRevision(t *testing.T) {
	s, _ := startTestSession(t, `i=0; while [ $i -lt 30 ]; do echo line$i; i=$((i+1)); sleep 0.01; done; sleep 30`)
	eventually(t, 10*time.Second, func() bool { return strings.Contains(screenText(t, s), "line29") }, "line29")
	last := s.Latest()
	if last.Rev < 5 {
		t.Fatalf("only %d revisions", last.Rev)
	}
	var prev string
	for r := uint64(1); r <= last.Rev; r++ {
		snap, ok := s.Snapshot(r)
		if !ok {
			t.Fatalf("rev %d of %d not kept", r, last.Rev)
		}
		if snap.Rev != r {
			t.Fatalf("Snapshot(%d).Rev = %d", r, snap.Rev)
		}
		cur := strings.Join(snap.State.Lines, "\n")
		if cur == prev && snap.State.Cursor == mustSnap(t, s, r-1).State.Cursor {
			t.Fatalf("rev %d holds the same screen as rev %d", r, r-1)
		}
		prev = cur
	}
	s.Stop(0)
	if got := s.Latest(); got.Rev != last.Rev || !strings.Contains(strings.Join(got.State.Lines, "\n"), "line29") {
		t.Fatalf("the last snapshot must outlive Stop: %+v", got.Rev)
	}
}

func mustSnap(t *testing.T, s *Session, r uint64) Snapshot {
	snap, _ := s.Snapshot(r)
	return snap
}
