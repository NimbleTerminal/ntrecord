package record

import (
	"slices"

	"nimbleterminal.dev/ntrecord/render"
)

// rowRevs says, for each row of cur, which revision made its text. prev is
// the screen before cur, which is revision rev, and prevRevs is its answer.
// scrolled is how many rows went from the top of the screen into history in
// between. A row that only moved keeps its revision; one that says something
// else than before is new.
func rowRevs(prev []string, prevRevs []uint64, cur []string, scrolled int, rev uint64) []uint64 {
	// from is the row of prev that row i of cur was, shift rows further down.
	from := func(i, shift int) bool {
		j := i + shift
		return j >= 0 && j < len(prev) && prev[j] == cur[i]
	}
	revs := make([]uint64, len(cur))
	shift := scrolled
	if scrolled <= 0 {
		shift = redrawnShift(prev, cur)
	}
	for i := range cur {
		switch {
		// After a scroll the same text in the same place is another line of it:
		// the output of a command run twice, say.
		case scrolled <= 0 && from(i, 0):
			revs[i] = prevRevs[i]
		case shift != 0 && from(i, shift):
			revs[i] = prevRevs[i+shift]
		default:
			revs[i] = rev
		}
	}
	return revs
}

// redrawnShift finds how far a program that draws its own screen moved a part
// of it, such as a log it scrolls: the shift that explains the most changed
// rows. One row is no evidence (a new layout may show the same words
// elsewhere), so at least two must agree; otherwise it is 0.
func redrawnShift(prev, cur []string) int {
	best, most := 0, 1
	for d := 1; d < max(len(prev), len(cur)); d++ {
		for _, shift := range []int{d, -d} {
			n := 0
			for i, l := range cur {
				j := i + shift
				if l != "" && (i >= len(prev) || prev[i] != l) && j >= 0 && j < len(prev) && prev[j] == l {
					n++
				}
			}
			if n > most {
				best, most = shift, n
			}
		}
	}
	return best
}

// statusRevs says, by id, which revision each program status is from: rev, if
// prev didn't have it as it is now.
func statusRevs(prev []render.ProgramStatus, prevRevs map[string]uint64, cur []render.ProgramStatus, rev uint64) map[string]uint64 {
	revs := make(map[string]uint64, len(cur))
	for _, st := range cur {
		revs[st.ID] = rev
		if slices.Contains(prev, st) {
			revs[st.ID] = prevRevs[st.ID]
		}
	}
	return revs
}
