package record

import (
	"slices"
	"strings"

	"nimbleterminal.dev/ntrecord/internal/tape"
	"nimbleterminal.dev/ntrecord/render"
)

// waitLines returns the part of the screen a text wait looks at, and the row
// it starts on.
func waitLines(r *render.Renderer, a tape.Action) ([]string, int, error) {
	g := a.Region // the whole screen, unless the scope is Region
	if a.Scope == "Line" {
		c, err := r.Cursor()
		if err != nil {
			return nil, 0, err
		}
		g = tape.Region{Row: c.Row, Rows: 1}
	}
	lines, _, err := r.Cells(g.Row, g.Col, g.Rows, g.Cols)
	return lines, g.Row, err
}

// waitText is waitLines as the text a wait's pattern sees.
func waitText(r *render.Renderer, a tape.Action) (string, error) {
	if a.Scope != "Region" {
		return r.Text(a.Scope)
	}
	lines, _, err := waitLines(r, a)
	return strings.Join(lines, "\n"), err
}

// screenAge follows a tape's screen for its waits for new text, as a Session
// does with its revisions.
type screenAge struct {
	rev    uint64
	lines  []string
	revs   []uint64 // for each of lines, the revision that made its text
	above  int      // rows in the history
	alt    bool
	inputs []uint64 // the revision before each input command
}

// update makes a new revision if the text on the screen changed.
func (s *screenAge) update(r *render.Renderer) error {
	lines, _, err := r.Cells(0, 0, 0, 0)
	if err != nil {
		return err
	}
	alt, err := r.AltScreen()
	if err != nil {
		return err
	}
	above, err := r.ScrollbackLen()
	if err != nil {
		return err
	}
	scrolled := above - s.above
	if alt || s.alt {
		scrolled = 0 // another screen: not a count of rows that left this one
	}
	if s.rev == 0 || scrolled != 0 || !slices.Equal(lines, s.lines) {
		s.rev++
		s.revs = rowRevs(s.lines, s.revs, lines, scrolled, s.rev)
	}
	s.lines, s.above, s.alt = lines, above, alt
	return nil
}
