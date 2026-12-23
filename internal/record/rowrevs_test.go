package record

import (
	"slices"
	"strings"
	"testing"
)

// Every row of the screen before is from revision 1; the screen after is
// revision 9.
func TestRowRevs(t *testing.T) {
	for _, tc := range []struct {
		name      string
		prev, cur string // a character is a row, a space an empty one
		scrolled  int
		want      string // o: old, n: new
	}{
		{"unchanged", "abc", "abc", 0, "ooo"},
		{"one row changed", "abc", "axc", 0, "ono"},
		{"scrolled", "abcd", "cdxy", 2, "oonn"},
		{"scrolled, the same rows printed again", "abcd", "cdcd", 2, "oonn"},
		{"scrolled off, the same screen printed again", "abcd", "abcx", 4, "nnnn"},
		{"a log redrawn a row higher, under a header", "habcf", "hbcxf", 0, "ooono"},
		{"a log redrawn a row lower", "habcf", "hxabf", 0, "onooo"},
		{"the same word in another layout", "abc ", "xyzb", 0, "nnnn"},
		{"a taller screen", "ab", "abxy", 0, "oonn"},
		{"a shorter screen", "abcd", "ab", 0, "oo"},
		{"moved by history leaving and coming back", "abcd", "xabc", -1, "nooo"},
	} {
		prev, cur := strings.Split(tc.prev, ""), strings.Split(tc.cur, "")
		for _, l := range [][]string{prev, cur} {
			for i := range l {
				l[i] = strings.TrimSpace(l[i])
			}
		}
		got := ""
		for _, r := range rowRevs(prev, slices.Repeat([]uint64{1}, len(prev)), cur, tc.scrolled, 9) {
			got += map[uint64]string{1: "o", 9: "n"}[r]
		}
		if got != tc.want {
			t.Errorf("%s: %q to %q: %s, want %s", tc.name, tc.prev, tc.cur, got, tc.want)
		}
	}
}
