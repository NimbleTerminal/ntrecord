package tape

import (
	"strings"
	"testing"
	"time"
)

func TestRegionWaitParsing(t *testing.T) {
	p, err := Parse(strings.NewReader("Wait+Region@2s 5,10,1,20 /a\\/b c/\nWait+Region 3,4 /x/ Enter\nWait+Region 3,0,0,8\nWait+Screen /y/\n"))
	if err != nil {
		t.Fatal(err)
	}
	if a := p.Actions[0]; a.Command != "Wait" || a.Scope != "Region" || a.Duration != 2*time.Second || a.Region != (Region{5, 10, 1, 20}) || a.Text != "a/b c" {
		t.Fatalf("%+v", a)
	}
	if a := p.Actions[1]; a.Region != (Region{Row: 3, Col: 4}) || a.Text != "x" || a.Duration != p.Config.WaitTimeout {
		t.Fatalf("rows and columns left out: %+v", a)
	}
	if a := p.Actions[2]; a.Command != "Enter" {
		t.Fatalf("a command on the same line: %+v", a)
	}
	if a := p.Actions[3]; a.Region != (Region{Row: 3, Cols: 8}) || a.Text != p.Config.WaitPattern {
		t.Fatalf("no pattern: %+v", a)
	}
	if a := p.Actions[4]; a.Scope != "Screen" || a.Region != (Region{}) {
		t.Fatalf("%+v", a)
	}
	for _, source := range []string{"Wait+Region", "Wait+Region /x/", "Wait+Region /1,2/", "Wait+Region\nEnter", "Wait+Region 5 /x/", "Wait+Region 1,2,3,4,5 /x/",
		"Wait+Region -1,0 /x/", "Wait+Region 0,0,-1 /x/", "Wait+Region a,b /x/", "Wait+Region 1,,2 /x/", "Wait+Region 0,99999999999999999999 /x/",
		"Wait+Region 0,9223372036854775807,1,9223372036854775807 /x/", "Wait+Region@0s 0,0 /x/", "Wait+Region 0,0 /(/"} {
		if p, err := Parse(strings.NewReader(source)); err == nil {
			t.Errorf("accepted %q: %+v", source, p.Actions)
		}
	}
}

func TestRegionString(t *testing.T) {
	for want, g := range map[string]Region{"5,0": {Row: 5}, "5,1,2": {5, 1, 2, 0}, "5,1,0,3": {5, 1, 0, 3}, "0,0,1,40": {0, 0, 1, 40}} {
		if got := g.String(); got != want {
			t.Errorf("%+v: %q, want %q", g, got, want)
		}
	}
}

func TestRegionFits(t *testing.T) {
	for _, tc := range []struct {
		region Region
		want   bool
	}{
		{Region{}, true},
		{Region{0, 0, 8, 40}, true},
		{Region{7, 39, 1, 1}, true},
		{Region{Row: 7, Col: 39}, true},
		{Region{Row: 8}, false},
		{Region{Col: 40}, false},
		{Region{1, 0, 8, 0}, false},
		{Region{0, 1, 0, 40}, false},
	} {
		if got := tc.region.Fits(40, 8); got != tc.want {
			t.Errorf("%s fits 40x8: %v", tc.region, got)
		}
	}
}
