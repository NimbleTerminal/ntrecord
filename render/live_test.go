package render

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestCellsTextAndRuns(t *testing.T) {
	r := newRenderer(t)
	write(t, r, "\x1b[1;31mAB\x1b[0m \x1b[38;2;1;2;3mC\x1b[0m")
	lines, runs, err := r.Cells(0, 0, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0] != "AB C" {
		t.Fatalf("lines = %q", lines)
	}
	want := []Run{
		{Col: 0, Len: 2, Text: "AB", Style: Style{FG: Color{Kind: ColorPalette, Index: 1}, Bold: true}},
		{Col: 2, Len: 1, Text: " ", Style: Style{}},
		{Col: 3, Len: 1, Text: "C", Style: Style{FG: Color{Kind: ColorRGB, R: 1, G: 2, B: 3}}},
	}
	if !reflect.DeepEqual(runs[0][:3], want) {
		t.Fatalf("runs = %+v", runs[0])
	}
}

func TestCellsRegion(t *testing.T) {
	r := newRenderer(t)
	write(t, r, "line0\r\nabcdefgh\r\nline2")
	lines, runs, err := r.Cells(1, 2, 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lines, []string{"cde"}) || len(runs) != 1 {
		t.Fatalf("lines = %q runs = %d", lines, len(runs))
	}
	all, _, _ := r.Cells(0, 0, 0, 0)
	if len(all) != r.Rows || all[2] != "line2" {
		t.Fatalf("all = %q", all)
	}
}

func TestCellsWideCharacters(t *testing.T) {
	r := newRenderer(t)
	write(t, r, "a字b")
	lines, _, err := r.Cells(0, 0, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if lines[0] != "a字b" {
		t.Fatalf("lines = %q", lines)
	}
	_, runs, _ := r.Cells(0, 0, 1, 0)
	if runs[0][0].Text != "a字b" || runs[0][0].Len != 4 {
		t.Fatalf("run = %+v (a wide character's text belongs to its run, spanning two cells)", runs[0][0])
	}
}

func TestCursorAndVisibility(t *testing.T) {
	r := newRenderer(t)
	// A fresh terminal here starts with the cursor hidden; programs show it.
	write(t, r, "\x1b[?25h\x1b[3;5H")
	c, err := r.Cursor()
	if err != nil {
		t.Fatal(err)
	}
	if c != (Cursor{Row: 2, Col: 4, Visible: true}) {
		t.Fatalf("cursor = %+v", c)
	}
	write(t, r, "\x1b[?25l")
	if c, _ = r.Cursor(); c.Visible {
		t.Fatal("cursor still visible")
	}
}

func TestTitle(t *testing.T) {
	r := newRenderer(t)
	write(t, r, "\x1b]2;hello\x07")
	if got := r.Title(); got != "hello" {
		t.Fatalf("title = %q", got)
	}
}

func TestAltScreen(t *testing.T) {
	r := newRenderer(t)
	if alt, _ := r.AltScreen(); alt {
		t.Fatal("alt at start")
	}
	write(t, r, "\x1b[?1049h")
	if alt, _ := r.AltScreen(); !alt {
		t.Fatal("not alt after 1049h")
	}
	write(t, r, "\x1b[?1049l")
	if alt, _ := r.AltScreen(); alt {
		t.Fatal("alt after 1049l")
	}
}

func TestPlacements(t *testing.T) {
	r := newRenderer(t)
	apc, err := os.ReadFile("testdata/kitty.apc")
	if err != nil {
		t.Fatal(err)
	}
	write(t, r, string(apc))
	ps, err := r.Placements()
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || !strings.HasPrefix(ps[0].Hash, "sha256:") || ps[0].Rows == 0 || ps[0].Cols == 0 {
		t.Fatalf("placements = %+v", ps)
	}
	img, err := r.PlacementImage(ps[0])
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() == 0 || b.Dy() == 0 {
		t.Fatalf("image bounds %v", b)
	}
}

func TestVisibleHashIgnoresRedraw(t *testing.T) {
	r := newRenderer(t)
	write(t, r, "\x1b[Hframe")
	h1, err := r.VisibleHash()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		write(t, r, "\x1b[Hframe")
	}
	h2, _ := r.VisibleHash()
	if h1 != h2 {
		t.Fatal("hash changed on an identical redraw")
	}
	write(t, r, "\x1b[Hfrxme")
	if h3, _ := r.VisibleHash(); h3 == h1 {
		t.Fatal("hash unchanged after a visible change")
	}
	write(t, r, "\x1b[Hframe\x1b]2;t\x07")
	if h4, _ := r.VisibleHash(); h4 == h1 {
		t.Fatal("hash unchanged after a title change")
	}
}

func TestCellsTrimLikeText(t *testing.T) {
	r := newRenderer(t)
	write(t, r, "$ ")
	lines, _, err := r.Cells(0, 0, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := r.Text("Line")
	if lines[0] != "$" || lines[0] != text {
		t.Fatalf("Cells %q, Text %q: written trailing spaces must be trimmed the same way", lines[0], text)
	}
}
