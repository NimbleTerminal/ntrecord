package render

import (
	"strings"
	"testing"
)

func TestResize(t *testing.T) {
	r := newRenderer(t) // 20x10
	write(t, r, "hello")
	before, _ := r.VisibleHash()
	ow, oh := r.OutputSize()
	if err := r.Resize(30, 5); err != nil {
		t.Fatal(err)
	}
	if r.Cols != 30 || r.Rows != 5 || r.Width != 30*r.CellWidth || r.Height != 5*r.CellHeight {
		t.Fatalf("size after resize: %dx%d cells, %dx%d px", r.Cols, r.Rows, r.Width, r.Height)
	}
	if w, h := r.OutputSize(); w-r.Width != ow-20*r.CellWidth || h-r.Height != oh-10*r.CellHeight {
		t.Fatalf("output size %dx%d lost its decorations", w, h)
	}
	if f := frame(t, r); f.Bounds().Dx() != r.Width && f.Bounds().Dx() != func() int { w, _ := r.OutputSize(); return w }() {
		t.Fatalf("frame is %v wide after resize", f.Bounds())
	}
	lines, _, err := r.Cells(0, 0, 0, 0)
	if err != nil || len(lines) != 5 || !strings.HasPrefix(lines[0], "hello") {
		t.Fatalf("cells after resize: %q %v", lines, err)
	}
	write(t, r, "\x1b[18t") // report the size in characters
	if got := string(r.TakeReplies()); got != "\x1b[8;5;30t" {
		t.Fatalf("size report %q", got)
	}
	if after, _ := r.VisibleHash(); after == before {
		t.Fatal("a resize left the visible hash unchanged")
	}
	if err := r.Resize(0, 5); err == nil {
		t.Fatal("Resize(0, 5) succeeded")
	}
}
