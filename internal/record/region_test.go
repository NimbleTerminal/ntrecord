package record

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nimbleterminal.dev/ntrecord/internal/tape"
)

// runRegionTape plays source on a 20x4 screen against a shell script and
// returns the last screen it recorded.
func runRegionTape(t *testing.T, mode tape.Mode, source, script string) (string, error) {
	t.Helper()
	p, err := tape.Parse(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	p.Config.Cols, p.Config.Rows, p.Config.Mode = 20, 4, mode
	out := filepath.Join(t.TempDir(), "region.txt")
	p.Config.Outputs = []string{out}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runErr := Run(ctx, Options{Config: p.Config, Tape: p, Command: []string{"/bin/sh", "-c", script}})
	text, _ := os.ReadFile(out)
	return string(text), runErr
}

// The region alone counts: "ok" is on the first row from the start, and in the
// left half of the third row before it is in the right half.
func TestRegionWait(t *testing.T) {
	script := `printf 'ok\n\nok'; sleep 0.5; printf '\033[3;11Hok   \033[4;1HLATE'; sleep 10`
	for name, mode := range map[string]tape.Mode{"Realtime": tape.Realtime, "Deterministic": tape.Deterministic} {
		t.Run(name, func(t *testing.T) {
			text, err := runRegionTape(t, mode, "Wait+Region@5s 2,10,1 /^ok$/", script)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(text, "LATE") {
				t.Fatalf("the wait ended before the region had the text:\n%s", text)
			}
		})
	}
}

func TestRegionWaitFailures(t *testing.T) {
	for _, tc := range []struct{ name, source, want string }{
		{"timeout", "Wait+Region@300ms 1,2,2,3 /ok/", `Wait+Region 1,2,2,3 timed out after 300ms waiting for /ok/; last text: "cde\nCDE"`},
		{"outside", "Wait+Region@5s 3,0,2 /ok/", "Wait+Region 3,0,2 is outside the 20x4 screen"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runRegionTape(t, tape.Realtime, tc.source, `printf 'ok\nabcdefg\nABCDEFG'; sleep 10`)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%v\nwant: %s", err, tc.want)
			}
		})
	}
}
