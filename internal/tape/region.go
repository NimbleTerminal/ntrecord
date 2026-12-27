package tape

import (
	"fmt"
	"strconv"
	"strings"
)

// Region is a rectangle of screen cells, rows and columns counted from 0;
// Rows or Cols of 0 extend to the edge.
type Region struct {
	Row, Col, Rows, Cols int
}

func parseRegion(s string) (Region, error) {
	parts := strings.Split(s, ",")
	if len(parts) < 2 || len(parts) > 4 {
		return Region{}, fmt.Errorf("Wait+Region requires ROW,COL[,ROWS[,COLS]], got %q", s)
	}
	var n [4]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || v > 8192 { // as large as a screen can be
			return Region{}, fmt.Errorf("invalid number %q in Wait+Region %q", p, s)
		}
		n[i] = v
	}
	return Region{Row: n[0], Col: n[1], Rows: n[2], Cols: n[3]}, nil
}

// String is the region as a tape writes it, without zeros it can leave out.
func (g Region) String() string {
	s := fmt.Sprintf("%d,%d", g.Row, g.Col)
	if g.Rows != 0 || g.Cols != 0 {
		s += fmt.Sprintf(",%d", g.Rows)
	}
	if g.Cols != 0 {
		s += fmt.Sprintf(",%d", g.Cols)
	}
	return s
}

// Fits reports whether the whole region is inside a screen of cols by rows.
func (g Region) Fits(cols, rows int) bool {
	return g.Row < rows && g.Col < cols && g.Row+g.Rows <= rows && g.Col+g.Cols <= cols
}
