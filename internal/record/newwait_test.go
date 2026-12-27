package record

import (
	"strings"
	"testing"

	"nimbleterminal.dev/ntrecord/internal/tape"
)

// Each script shows ok, reads a line, and shows LATE together with an ok that
// is new. The last wait must not end on an ok from before.
func TestNewWait(t *testing.T) {
	for _, tc := range []struct{ name, source, script string }{
		{"printed again", "Enter\nWait+Screen@5s new /ok/",
			`echo ok; read x; echo busy; sleep 0.5; printf 'ok LATE'; sleep 10`},
		{"scrolled", "Enter\nWait+Screen@5s new /ok/",
			`printf 'a\nb\nok\n'; read x; echo c; sleep 0.5; printf 'd\nok LATE'; sleep 10`},
		{"redrawn in place", "Enter\nWait+Screen@5s new /ok/",
			`echo ok; read x; sleep 0.3; printf '\033[2J\033[Hbusy'; sleep 0.3; printf '\033[2J\033[Hok\nLATE'; sleep 10`},
		{"region", "Enter\nWait+Region@5s 0,0,1,2 new /ok/",
			`echo ok; read x; echo ok; sleep 0.3; printf '\033[2J\033[Hbusy'; sleep 0.3; printf '\033[2J\033[Hok\nLATE'; sleep 10`},
		{"cursor line", "Enter\nWait+Line@5s new /ok/",
			`stty -echo; printf 'ok'; read x; sleep 0.5; printf '\n\nLATE ok'; sleep 10`},
		{"back from the alternate screen", "Wait+Screen@5s /alt/\nEnter\nWait+Screen@5s new /ok/",
			`stty -echo; printf 'a\nb\nc\nd\ne\nok'; sleep 0.3; printf '\033[?1049h\033[Halt\033[4;1Hok'; read x; printf '\033[?1049l'; sleep 0.5; printf '\nok LATE'; sleep 10`},
		{"since two inputs ago", "Down\nEnter\nWait+Screen@5s new=2 /ok/",
			`stty -echo -icanon; echo ok; dd bs=1 count=1 2>/dev/null >&2; sleep 0.5; printf 'ok LATE'; sleep 10`},
		{"since the wait began", "Wait+Screen@5s new=0 /ok/",
			`echo ok; sleep 0.5; printf 'ok LATE'; sleep 10`},
	} {
		for name, mode := range map[string]tape.Mode{"Realtime": tape.Realtime, "Deterministic": tape.Deterministic} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				text, err := runRegionTape(t, mode, "Wait+Screen@5s /ok/\n"+tc.source, tc.script)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(text, "LATE") {
					t.Fatalf("the wait ended on old text:\n%s", text)
				}
			})
		}
	}
}

// What an earlier input brought is not new after a later one, but new=2 has it.
func TestNewWaitCountsInputs(t *testing.T) {
	script := `stty -echo; echo start; read x; echo ok; read x; sleep 10`
	source := "Wait+Screen@5s /start/\nEnter\nWait+Screen@5s /ok/\nEnter\nWait+Screen@500ms "
	if _, err := runRegionTape(t, tape.Realtime, source+"new=2 /ok/", script); err != nil {
		t.Errorf("new=2: %v", err)
	}
	_, err := runRegionTape(t, tape.Realtime, source+"new /ok/", script)
	if want := `Wait+Screen timed out after 500ms waiting for new /ok/; last text: "start\nok"`; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("new: %v\nwant: %s", err, want)
	}
}
