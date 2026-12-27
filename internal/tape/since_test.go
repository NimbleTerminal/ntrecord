package tape

import (
	"strings"
	"testing"
	"time"
)

func TestNewWaitParsing(t *testing.T) {
	p, err := Parse(strings.NewReader(`Wait+Screen new=0 /a/
Type "x"
Down 3
Sleep 1ms
ScrollUp
Paste
Wait+Screen@2s new /b c/
Wait+Region 1,2 new=2 /d/
Wait+Line new=3
Wait new
Ctrl+C
Wait+Screen new=4 /e/
Wait+Screen /new/
`))
	if err != nil {
		t.Fatal(err)
	}
	var waits []Action
	for _, a := range p.Actions {
		if a.Command == "Wait" {
			waits = append(waits, a)
		}
	}
	for i, want := range []struct {
		scope, text string
		isNew       bool
		since       int
	}{
		{"Screen", "a", true, 0},
		{"Screen", "b c", true, 1},
		{"Region", "d", true, 2},
		{"Line", p.Config.WaitPattern, true, 3},
		{"Line", p.Config.WaitPattern, true, 1},
		{"Screen", "e", true, 4},
		{"Screen", "new", false, 0},
	} {
		if a := waits[i]; a.Scope != want.scope || a.Text != want.text || a.New != want.isNew || a.Since != want.since {
			t.Errorf("wait %d: %+v, want %+v", i, a, want)
		}
	}
	if len(waits) != 7 || waits[1].Duration != 2*time.Second || waits[2].Region != (Region{Row: 1, Col: 2}) {
		t.Errorf("%+v", waits)
	}
	for source, want := range map[string]string{
		"Wait+Screen new /x/":                        "Wait+Screen new=1: the number of input commands before it is 0",
		"ScrollUp\nWait+Screen new /x/":              "Wait+Screen new=1: the number of input commands before it is 0",
		"Enter\nWait+Screen new=2 /x/":               "Wait+Screen new=2: the number of input commands before it is 1",
		"Enter\nWait+Screen new= /x/":                "invalid",
		"Enter\nWait+Screen new=-1 /x/":              "invalid",
		"Enter\nWait+Screen new=x /x/":               "invalid",
		"Enter\nWait+Screen new=9999999999999999999": "invalid",
		"Enter\nWait+Screen newer /x/":               "unknown command",
		"Enter\nWait+Screen\nnew":                    "unknown command",
		"Enter\nWait+Status done new":                "filter",
	} {
		if p, err := Parse(strings.NewReader(source)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q (%+v)", source, err, want, p)
		}
	}
}
