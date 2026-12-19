package render

import (
	"fmt"
	"strings"
	"testing"
)

func TestScrollback(t *testing.T) {
	r := newRenderer(t) // 20x10
	var b strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, "\x1b[1mline%d\x1b[0m\r\n", i)
	}
	write(t, r, b.String())
	hashBefore, _ := r.VisibleHash()
	screenBefore, _, _ := r.Cells(0, 0, 0, 0)
	n, err := r.ScrollbackLen()
	if err != nil || n != 21 { // line0..line20 scrolled off; line21..line29 and the cursor's row remain
		t.Fatalf("ScrollbackLen = %d, %v", n, err)
	}
	lines, runs, err := r.Scrollback(0, n)
	if err != nil || len(lines) != n || lines[0] != "line0" || lines[n-1] != "line20" {
		t.Fatalf("Scrollback(0, %d) = %q, %v", n, lines, err)
	}
	if len(runs[3]) == 0 || !runs[3][0].Style.Bold {
		t.Fatalf("runs keep styles: %+v", runs[3])
	}
	// A page boundary (10 rows) in the middle, and clamping at the end.
	if mid, _, _ := r.Scrollback(8, 5); strings.Join(mid, ",") != "line8,line9,line10,line11,line12" {
		t.Fatalf("Scrollback(8, 5) = %q", mid)
	}
	if tail, _, _ := r.Scrollback(19, 50); strings.Join(tail, ",") != "line19,line20" {
		t.Fatalf("Scrollback(19, 50) = %q", tail)
	}
	if none, _, err := r.Scrollback(30, 5); err != nil || len(none) != 0 {
		t.Fatalf("Scrollback past the end = %q, %v", none, err)
	}
	// Reading history leaves the screen as it was.
	screenAfter, _, _ := r.Cells(0, 0, 0, 0)
	hashAfter, _ := r.VisibleHash()
	if strings.Join(screenAfter, "\n") != strings.Join(screenBefore, "\n") || hashAfter != hashBefore {
		t.Fatalf("the screen moved: %q", screenAfter)
	}
	write(t, r, "more\r\n")
	if now, _, _ := r.Cells(0, 0, 0, 0); now[len(now)-2] != "more" {
		t.Fatalf("new output after reading history: %q", now)
	}
}
