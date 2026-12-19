package render

import (
	"image"
	"image/color"
	"image/draw"
	"strings"
	"testing"
)

// writePlaceholderImage draws a 3x2-cell virtual placement of image 43 at
// row 1, col 2, with text before and after it on the same rows.
func writePlaceholderImage(t *testing.T, r *Renderer) {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 3*r.CellWidth, 2*r.CellHeight))
	draw.Draw(im, im.Bounds(), image.NewUniform(color.RGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	virtualPNG(t, r, 43, 1, im, 3, 2)
	row := func(n int) string {
		return "\x1b[38;2;0;0;43m" + placeholderText(n, 0) + placeholderText(n, 1) + placeholderText(n, 2) + "\x1b[0m"
	}
	write(t, r, "title\r\nab"+row(0)+"cd\r\nab"+row(1)+"\r\n")
}

func TestCellsBlankPlaceholders(t *testing.T) {
	r := newRenderer(t)
	writePlaceholderImage(t, r)
	lines, runs, err := r.Cells(0, 0, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if lines[1] != "ab   cd" || lines[2] != "ab" {
		t.Fatalf("lines = %q", lines)
	}
	for _, l := range lines {
		if strings.ContainsRune(l, kittyPlaceholder) {
			t.Fatalf("placeholder characters leaked into text: %q", l)
		}
	}
	var img *Run
	for i := range runs[1] {
		if runs[1][i].Image != 0 {
			img = &runs[1][i]
		}
	}
	if img == nil || img.Image != 43 || img.Col != 2 || img.Len != 3 || img.Style != (Style{}) {
		t.Fatalf("row 1 runs = %+v", runs[1])
	}
	// Trailing placeholder cells are part of the line's runs, not trimmed away.
	if n := len(runs[2]); n == 0 || runs[2][n-1].Image != 43 {
		t.Fatalf("row 2 runs = %+v", runs[2])
	}
}

func TestPlacementsIncludeVirtual(t *testing.T) {
	r := newRenderer(t)
	writePlaceholderImage(t, r)
	ps, err := r.Placements()
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 {
		t.Fatalf("placements = %+v", ps)
	}
	p := ps[0]
	if !p.Virtual || p.ID != 43 || p.Row != 1 || p.Col != 2 || p.Rows != 2 || p.Cols != 3 || p.Hash == "" {
		t.Fatalf("virtual placement = %+v", p)
	}
	if img, err := r.PlacementImage(p); err != nil || img.Bounds().Dx() != 3*r.CellWidth {
		t.Fatalf("PlacementImage: %v", err)
	}
	// Overwriting every placeholder removes it from the list.
	write(t, r, "\x1b[2;3H   \x1b[3;3H   ")
	if ps, _ := r.Placements(); len(ps) != 0 {
		t.Fatalf("after overwrite: %+v", ps)
	}
}

func TestHashSeesImageSwap(t *testing.T) {
	r := newRenderer(t)
	writePlaceholderImage(t, r)
	before, _ := r.VisibleHash()
	im := image.NewNRGBA(image.Rect(0, 0, 3*r.CellWidth, 2*r.CellHeight))
	draw.Draw(im, im.Bounds(), image.NewUniform(color.RGBA{0, 255, 0, 255}), image.Point{}, draw.Src)
	virtualPNG(t, r, 43, 1, im, 3, 2) // same id, new pixels, same placeholder cells
	if after, _ := r.VisibleHash(); after == before {
		t.Fatal("replacing a virtual image's pixels left the visible hash unchanged")
	}
}
