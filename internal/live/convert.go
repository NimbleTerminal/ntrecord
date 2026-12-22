package live

import (
	"fmt"

	wire "nimbleterminal.dev/ntrecord/live"
	"nimbleterminal.dev/ntrecord/render"
)

// The protocol's types are plain data in a cgo-free package; these convert
// the renderer's values into them.

func wireColor(c render.Color) *wire.Color {
	switch c.Kind {
	case render.ColorPalette:
		i := int(c.Index)
		return &wire.Color{Idx: &i}
	case render.ColorRGB:
		return &wire.Color{RGB: fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)}
	}
	return nil
}

func wireStyle(s render.Style) wire.Style {
	return wire.Style{FG: wireColor(s.FG), BG: wireColor(s.BG), Bold: s.Bold, Faint: s.Faint, Italic: s.Italic,
		Underline: s.Underline, Blink: s.Blink, Inverse: s.Inverse, Invisible: s.Invisible, Strikethrough: s.Strikethrough}
}

func wireRuns(rows [][]render.Run) [][]wire.Run {
	if rows == nil {
		return nil
	}
	out := make([][]wire.Run, len(rows))
	for i, row := range rows {
		out[i] = make([]wire.Run, len(row))
		for j, r := range row {
			out[i][j] = wire.Run{Col: r.Col, Len: r.Len, Text: r.Text, Style: wireStyle(r.Style), Image: r.Image}
		}
	}
	return out
}

func wireCursor(c render.Cursor) wire.Cursor {
	return wire.Cursor{Row: c.Row, Col: c.Col, Visible: c.Visible}
}

func wireImages(ps []render.Placement) []wire.Image {
	out := make([]wire.Image, 0, len(ps))
	for _, p := range ps {
		out = append(out, wire.Image{ID: p.ID, Row: p.Row, Col: p.Col, Rows: p.Rows, Cols: p.Cols,
			PixelWidth: p.PixelWidth, PixelHeight: p.PixelHeight, Hash: p.Hash, Virtual: p.Virtual})
	}
	return out
}

func wireStatuses(st []render.ProgramStatus) []wire.Status {
	out := make([]wire.Status, 0, len(st))
	for _, s := range st {
		w := wire.Status{ID: s.ID, State: s.State, Kind: s.Kind, App: s.App, Title: s.Title, Message: s.Message}
		if s.Progress >= 0 {
			p := s.Progress
			w.Progress = &p
		}
		out = append(out, w)
	}
	return out
}
