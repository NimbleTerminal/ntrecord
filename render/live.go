package render

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"strings"

	vt "go.mitchellh.com/libghostty"
)

// ColorKind says how a cell color was set.
type ColorKind uint8

const (
	ColorDefault ColorKind = iota // the terminal's default foreground or background
	ColorPalette                  // a palette index (Index)
	ColorRGB                      // a direct color (R, G, B)
)

// Color is a cell color as the program set it, so a viewer can apply its own theme.
type Color struct {
	Kind    ColorKind
	Index   uint8
	R, G, B uint8
}

// Style is a cell's visible attributes.
type Style struct {
	FG, BG                                                                   Color
	Bold, Faint, Italic, Underline, Blink, Inverse, Invisible, Strikethrough bool
}

// Run is a stretch of cells on one line sharing a Style. Col and Len count
// cells; Text is what they show (a wide character spans two cells).
type Run struct {
	Col   int    `json:"col"`
	Len   int    `json:"len"`
	Text  string `json:"text"`
	Style Style  `json:"style"`
	// Image is the id of the Kitty image these cells show through Unicode
	// placeholders; their text is blank and their style default.
	Image uint32 `json:"image,omitempty"`
}

// Cursor is the cursor's cell position in the viewport and whether it shows.
type Cursor struct {
	Row     int  `json:"row"`
	Col     int  `json:"col"`
	Visible bool `json:"visible"`
}

// Placement is a visible Kitty graphics placement. Hash identifies the decoded
// pixels ("sha256:<hex>"), so identical images share a hash.
type Placement struct {
	ID          uint32 `json:"id"`
	Row         int    `json:"row"`
	Col         int    `json:"col"`
	Rows        int    `json:"rows"`
	Cols        int    `json:"cols"`
	PixelWidth  int    `json:"pixel_width"`
	PixelHeight int    `json:"pixel_height"`
	Hash        string `json:"hash"`
	// Virtual placements are shown through Unicode placeholder cells; Row,
	// Col, Rows and Cols bound the cells currently showing it.
	Virtual bool `json:"virtual,omitempty"`
	image   *image.NRGBA
}

type colorJSON struct {
	Idx *int   `json:"idx,omitempty"`
	RGB string `json:"rgb,omitempty"`
}

func (c Color) json() *colorJSON {
	switch c.Kind {
	case ColorPalette:
		i := int(c.Index)
		return &colorJSON{Idx: &i}
	case ColorRGB:
		return &colorJSON{RGB: fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)}
	}
	return nil
}

// MarshalJSON writes {"idx":N} for a palette color, {"rgb":"#rrggbb"} for a
// direct color and null for the default.
func (c Color) MarshalJSON() ([]byte, error) { return json.Marshal(c.json()) }

// MarshalJSON writes fg and bg only when set and attributes only when on.
func (s Style) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		FG            *colorJSON `json:"fg,omitempty"`
		BG            *colorJSON `json:"bg,omitempty"`
		Bold          bool       `json:"bold,omitempty"`
		Faint         bool       `json:"faint,omitempty"`
		Italic        bool       `json:"italic,omitempty"`
		Underline     bool       `json:"underline,omitempty"`
		Blink         bool       `json:"blink,omitempty"`
		Inverse       bool       `json:"inverse,omitempty"`
		Invisible     bool       `json:"invisible,omitempty"`
		Strikethrough bool       `json:"strikethrough,omitempty"`
	}{s.FG.json(), s.BG.json(), s.Bold, s.Faint, s.Italic, s.Underline, s.Blink, s.Inverse, s.Invisible, s.Strikethrough})
}

func colorFrom(c vt.StyleColor) Color {
	switch c.Tag {
	case vt.StyleColorPalette:
		return Color{Kind: ColorPalette, Index: c.Palette}
	case vt.StyleColorRGB:
		return Color{Kind: ColorRGB, R: c.RGB.R, G: c.RGB.G, B: c.RGB.B}
	}
	return Color{}
}

func styleFrom(s *vt.Style) Style {
	if s == nil {
		return Style{}
	}
	return Style{
		FG: colorFrom(s.FgColor()), BG: colorFrom(s.BgColor()),
		Bold: s.Bold(), Faint: s.Faint(), Italic: s.Italic(), Underline: s.Underline() != vt.UnderlineNone,
		Blink: s.Blink(), Inverse: s.Inverse(), Invisible: s.Invisible(), Strikethrough: s.Strikethrough(),
	}
}

// Cells returns the text and style runs of a region of the viewport. rows or
// cols of 0 extend to the edge. Lines have trailing spaces trimmed, written or
// not, exactly like Text; trailing default-style blank cells produce no run.
func (r *Renderer) Cells(row, col, rows, cols int) (lines []string, runs [][]Run, err error) {
	if err = r.state.Update(r.term); err != nil {
		return nil, nil, err
	}
	if rows <= 0 {
		rows = r.Rows - row
	}
	if cols <= 0 {
		cols = r.Cols - col
	}
	if err = r.state.RowIterator(r.rows); err != nil {
		return nil, nil, err
	}
	var images map[[2]uint32]bool // images placeholders can show, looked up once when needed
	for y := 0; r.rows.Next(); y++ {
		if y < row || y >= row+rows {
			continue
		}
		if err = r.rows.Cells(r.cells); err != nil {
			return nil, nil, err
		}
		var text strings.Builder
		var lineRuns []Run
		lastText := 0 // text length up to the last non-blank cell
		lastRun := 0  // runs up to the last run that isn't a blank default
		var prev *placeholderCell
		for x := 0; r.cells.Next(); x++ {
			if x >= col+cols {
				continue
			}
			// Placeholders inherit from the cell to their left, so decode
			// from the start of the row even when the region starts later.
			ph, e := r.cellPlaceholder(prev)
			if e != nil {
				return nil, nil, e
			}
			prev = ph
			if x < col {
				continue
			}
			if ph != nil { // a cell of a Kitty image: blank text, marked run
				if images == nil {
					if images, err = r.virtualImageKeys(); err != nil {
						return nil, nil, err
					}
				}
				id := ph.imageID()
				text.WriteByte(' ')
				if !images[[2]uint32{id, ph.placement}] {
					// No such image: the cell shows nothing, like a blank cell.
					if n := len(lineRuns); n > 0 && lineRuns[n-1].Style == (Style{}) && lineRuns[n-1].Image == 0 {
						lineRuns[n-1].Len++
						lineRuns[n-1].Text += " "
					} else {
						lineRuns = append(lineRuns, Run{Col: x - col, Len: 1, Text: " "})
					}
					continue
				}
				if n := len(lineRuns); n > 0 && lineRuns[n-1].Image == id {
					lineRuns[n-1].Len++
					lineRuns[n-1].Text += " "
				} else {
					lineRuns = append(lineRuns, Run{Col: x - col, Len: 1, Text: " ", Image: id})
				}
				lastRun = len(lineRuns)
				continue
			}
			raw, e := r.cells.Raw()
			if e != nil {
				return nil, nil, e
			}
			wide, e := raw.Wide()
			if e != nil {
				return nil, nil, e
			}
			st, e := r.cells.Style()
			if e != nil {
				return nil, nil, e
			}
			s := styleFrom(st)
			blank := false
			before := text.Len()
			switch wide {
			case vt.CellWideSpacerTail, vt.CellWideSpacerHead:
				// The second half of a wide character: no text of its own.
			default:
				g, e := r.cells.AppendGraphemes(nil)
				if e != nil {
					return nil, nil, e
				}
				if len(g) == 0 {
					text.WriteByte(' ')
					blank = true
				} else {
					text.Write(g)
					lastText = text.Len()
				}
			}
			cellText := text.String()[before:]
			if n := len(lineRuns); n > 0 && lineRuns[n-1].Style == s && lineRuns[n-1].Image == 0 {
				lineRuns[n-1].Len++
				lineRuns[n-1].Text += cellText
			} else {
				lineRuns = append(lineRuns, Run{Col: x - col, Len: 1, Text: cellText, Style: s})
			}
			if !blank || s != (Style{}) {
				lastRun = len(lineRuns)
			}
		}
		lineRuns = lineRuns[:lastRun]
		// A default-style run ending the line stops at its last visible character.
		if n := len(lineRuns); n > 0 && lineRuns[n-1].Style == (Style{}) && lineRuns[n-1].Image == 0 {
			last := &lineRuns[n-1]
			trimmed := strings.TrimRight(last.Text, " ")
			last.Len -= len(last.Text) - len(trimmed)
			last.Text = trimmed
		}
		lines = append(lines, strings.TrimRight(text.String()[:lastText], " "))
		runs = append(runs, lineRuns)
	}
	return lines, runs, nil
}

// Cursor reports the cursor position in the viewport and its visibility.
func (r *Renderer) Cursor() (Cursor, error) {
	if err := r.state.Update(r.term); err != nil {
		return Cursor{}, err
	}
	c, err := r.state.Cursor()
	if err != nil {
		return Cursor{}, err
	}
	visible, err := r.term.CursorVisible() // DECTCEM, independent of the blink phase
	if err != nil {
		return Cursor{}, err
	}
	if !c.ViewportHasValue {
		return Cursor{Visible: false}, nil
	}
	return Cursor{Row: int(c.ViewportY), Col: int(c.ViewportX), Visible: visible}, nil
}

// Title is the window title the program set with OSC 0 or 2, or "".
func (r *Renderer) Title() string {
	t, err := r.term.Title()
	if err != nil {
		return ""
	}
	return t
}

// AltScreen reports whether the program is on the alternate screen.
func (r *Renderer) AltScreen() (bool, error) {
	s, err := r.term.ActiveScreen()
	return s == vt.ScreenAlternate, err
}

// Placements lists the visible Kitty graphics placements in a stable order.
func (r *Renderer) Placements() ([]Placement, error) {
	if err := r.snapshotImages(); err != nil {
		return nil, err
	}
	var out []Placement
	for _, p := range r.placements {
		if p.image == nil || p.meta.IsVirtual {
			continue // virtual placements are found through their cells below
		}
		g := p.geometry
		sum := sha256.Sum256(p.image.Pix)
		out = append(out, Placement{
			ID: p.meta.ImageID, Row: int(g.ViewportRow), Col: int(g.ViewportCol),
			Rows: int(g.GridRows), Cols: int(g.GridCols),
			PixelWidth: p.image.Bounds().Dx(), PixelHeight: p.image.Bounds().Dy(),
			Hash: "sha256:" + hex.EncodeToString(sum[:]), image: p.image,
		})
	}
	virtual, err := r.virtualPlacements()
	if err != nil {
		return nil, err
	}
	return append(out, virtual...), nil
}

// cellPlaceholder decodes the current cell of r.cells if it is a Kitty
// Unicode placeholder, inheriting omitted fields from prev (the cell to its left).
func (r *Renderer) cellPlaceholder(prev *placeholderCell) (*placeholderCell, error) {
	text, err := r.cells.Graphemes()
	if err != nil || len(text) == 0 || text[0] != kittyPlaceholder {
		return nil, err
	}
	st, err := r.cells.Style()
	if err != nil {
		return nil, err
	}
	p := decodePlaceholder(text, st.FgColor(), st.UnderlineColor())
	p.inherit(prev)
	return p, nil
}

func (p *placeholderCell) imageID() uint32 { return p.low | uint32(p.high)<<24 }

// virtualImageKeys lists the (image, placement) pairs placeholder cells can
// show; placement 0 selects any virtual placement of the image.
func (r *Renderer) virtualImageKeys() (map[[2]uint32]bool, error) {
	if err := r.snapshotImages(); err != nil {
		return nil, err
	}
	keys := map[[2]uint32]bool{}
	for _, p := range r.placements {
		if p.meta.IsVirtual && p.image != nil {
			keys[[2]uint32{p.meta.ImageID, p.meta.PlacementID}] = true
			keys[[2]uint32{p.meta.ImageID, 0}] = true
		}
	}
	return keys, nil
}

// blankPlaceholders turns each Kitty placeholder cell (U+10EEEE and its
// diacritics) in a row's text into one space: an image cell has no text.
func blankPlaceholders(s string) string {
	if !strings.ContainsRune(s, kittyPlaceholder) {
		return s
	}
	rs := []rune(s)
	var b strings.Builder
	for i := 0; i < len(rs); i++ {
		if rs[i] != kittyPlaceholder {
			b.WriteRune(rs[i])
			continue
		}
		b.WriteByte(' ')
		for k := 0; k < 3 && i+1 < len(rs); k++ {
			if _, ok := placeholderDiacriticIndex[uint32(rs[i+1])]; !ok {
				break
			}
			i++
		}
	}
	return b.String()
}

// virtualPlacements lists the virtual placements that placeholder cells in
// the viewport show, each bounded by the cells showing it. r.placements must
// be current (snapshotImages).
func (r *Renderer) virtualPlacements() ([]Placement, error) {
	type key struct{ image, placement uint32 }
	targets := map[key]placement{}
	for _, p := range r.placements {
		if !p.meta.IsVirtual || p.image == nil {
			continue
		}
		targets[key{p.meta.ImageID, p.meta.PlacementID}] = p
		k := key{p.meta.ImageID, 0} // placement 0 selects any virtual placement
		if old, ok := targets[k]; !ok || p.meta.PlacementID < old.meta.PlacementID {
			targets[k] = p
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}
	if err := r.state.Update(r.term); err != nil {
		return nil, err
	}
	if err := r.state.RowIterator(r.rows); err != nil {
		return nil, err
	}
	type box struct {
		p                      placement
		top, left, bottom, rgt int
	}
	var order []key
	boxes := map[key]*box{}
	for y := 0; r.rows.Next(); y++ {
		if err := r.rows.Cells(r.cells); err != nil {
			return nil, err
		}
		var prev *placeholderCell
		for x := 0; r.cells.Next(); x++ {
			ph, err := r.cellPlaceholder(prev)
			if err != nil {
				return nil, err
			}
			prev = ph
			if ph == nil {
				continue
			}
			t, ok := targets[key{ph.imageID(), ph.placement}]
			if !ok {
				continue
			}
			k := key{t.meta.ImageID, t.meta.PlacementID}
			b := boxes[k]
			if b == nil {
				b = &box{p: t, top: y, left: x, bottom: y, rgt: x}
				boxes[k] = b
				order = append(order, k)
			}
			b.top, b.left = min(b.top, y), min(b.left, x)
			b.bottom, b.rgt = max(b.bottom, y), max(b.rgt, x)
		}
	}
	var out []Placement
	for _, k := range order {
		b := boxes[k]
		sum := sha256.Sum256(b.p.image.Pix)
		out = append(out, Placement{
			ID: k.image, Row: b.top, Col: b.left, Rows: b.bottom - b.top + 1, Cols: b.rgt - b.left + 1,
			PixelWidth: b.p.image.Bounds().Dx(), PixelHeight: b.p.image.Bounds().Dy(),
			Hash: "sha256:" + hex.EncodeToString(sum[:]), Virtual: true, image: b.p.image,
		})
	}
	return out, nil
}

// PlacementImage returns the decoded pixels of a placement from Placements.
func (r *Renderer) PlacementImage(p Placement) (image.Image, error) {
	if p.image == nil {
		return nil, errors.New("render: placement has no image")
	}
	return p.image, nil
}

// VisibleState is what a viewer sees at one moment: text and styles, cursor, title,
// screen, image placements (without pixels) and program statuses. It is a
// copy; later output does not change it.
type VisibleState struct {
	Cols, Rows int
	Lines      []string
	Runs       [][]Run
	Cursor     Cursor
	Title      string
	AltScreen  bool
	Placements []Placement
	Statuses   []ProgramStatus
}

// VisibleState captures what a viewer sees now.
func (r *Renderer) VisibleState() (VisibleState, error) {
	f := VisibleState{Cols: r.Cols, Rows: r.Rows, Title: r.Title()}
	var err error
	if f.Lines, f.Runs, err = r.Cells(0, 0, 0, 0); err != nil {
		return VisibleState{}, err
	}
	if f.Cursor, err = r.Cursor(); err != nil {
		return VisibleState{}, err
	}
	if f.AltScreen, err = r.AltScreen(); err != nil {
		return VisibleState{}, err
	}
	if f.Placements, err = r.Placements(); err != nil {
		return VisibleState{}, err
	}
	for i := range f.Placements {
		f.Placements[i].image = nil // keep snapshots small; pixels are fetched live
	}
	f.Statuses = r.ProgramStatuses()
	return f, nil
}

// VisibleHash summarizes everything a viewer would see: cell text and style,
// cursor, title, alternate screen, image placements and program statuses.
// Rewriting an identical frame leaves it unchanged.
func (r *Renderer) VisibleHash() (uint64, error) {
	f, err := r.VisibleState()
	if err != nil {
		return 0, err
	}
	return f.Hash(), nil
}

// Hash summarizes everything visible: equal states hash equal.
func (f VisibleState) Hash() uint64 {
	h := fnv.New64a()
	num := func(v int) { var b [8]byte; binary.LittleEndian.PutUint64(b[:], uint64(v)); h.Write(b[:]) }
	num(f.Cols)
	num(f.Rows)
	for i, l := range f.Lines {
		h.Write([]byte(l))
		h.Write([]byte{0})
		for _, run := range f.Runs[i] {
			num(run.Col)
			num(run.Len)
			num(int(run.Image))
			s := run.Style
			h.Write([]byte{byte(s.FG.Kind), s.FG.Index, s.FG.R, s.FG.G, s.FG.B, byte(s.BG.Kind), s.BG.Index, s.BG.R, s.BG.G, s.BG.B})
			flags := 0
			for j, b := range []bool{s.Bold, s.Faint, s.Italic, s.Underline, s.Blink, s.Inverse, s.Invisible, s.Strikethrough} {
				if b {
					flags |= 1 << j
				}
			}
			num(flags)
		}
	}
	num(f.Cursor.Row)
	num(f.Cursor.Col)
	if f.Cursor.Visible {
		num(1)
	}
	h.Write([]byte(f.Title))
	h.Write([]byte{0})
	if f.AltScreen {
		num(1)
	}
	for _, p := range f.Placements {
		h.Write([]byte(p.Hash))
		if p.Virtual {
			num(1)
		}
		num(p.Row)
		num(p.Col)
		num(p.Rows)
		num(p.Cols)
	}
	for _, s := range f.Statuses {
		h.Write([]byte(s.ID + "\x00" + s.State + "\x00" + s.Kind + "\x00" + s.App + "\x00" + s.Title + "\x00" + s.Message))
		num(s.Progress)
	}
	return h.Sum64()
}
