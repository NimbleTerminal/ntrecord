package render

import "errors"

// ScrollbackLen returns how many rows of history are kept above the screen.
// The alternate screen has none.
func (r *Renderer) ScrollbackLen() (int, error) {
	n, err := r.term.ScrollbackRows()
	return int(n), err
}

// Scrollback returns rows [from, from+n) of the history above the screen,
// oldest first (row 0 is the oldest kept), as text and style runs trimmed
// like Cells. Rows past the end are left out. The screen is unchanged.
func (r *Renderer) Scrollback(from, n int) (lines []string, runs [][]Run, err error) {
	total, err := r.ScrollbackLen()
	if err != nil {
		return nil, nil, err
	}
	if from < 0 || n < 0 {
		return nil, nil, errors.New("render: scrollback from and n must not be negative")
	}
	end := min(from+n, total)
	if from >= end {
		return []string{}, [][]Run{}, nil
	}
	// The viewport is scrolled to each page of history, read, and put back at
	// the bottom; nothing else runs in between (calls are serialized).
	defer func() {
		if e := r.term.ScrollViewportBottom(); err == nil && e != nil {
			err = e
		}
	}()
	for row := from; row < end; {
		if err := r.term.ScrollViewportRow(uint(row)); err != nil {
			return nil, nil, err
		}
		page := min(r.Rows, end-row)
		l, rs, err := r.Cells(0, 0, page, 0)
		if err != nil {
			return nil, nil, err
		}
		lines, runs = append(lines, l...), append(runs, rs...)
		row += page
	}
	return lines, runs, nil
}
