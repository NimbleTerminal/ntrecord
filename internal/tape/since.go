package tape

import (
	"fmt"
	"strconv"
	"strings"
)

// IsInput reports whether a sends something to the program.
func (a Action) IsInput() bool {
	return a.Command == "Type" || a.Command == "Paste" || isKey(a.Command) && a.Command != "ScrollUp" && a.Command != "ScrollDown"
}

// parseNew reads a wait's "new" or "new=N", if word is one: only text that
// appeared since before the Nth input command back counts (1 by default, 0
// for since the wait began). inputs is how many the tape has so far.
func parseNew(word string, inputs int) (since int, ok bool, err error) {
	key, n, counted := strings.Cut(word, "=")
	if key != "new" {
		return 0, false, nil
	}
	since = 1
	if counted {
		if since, err = strconv.Atoi(n); err != nil || since < 0 {
			return 0, false, fmt.Errorf("invalid number of input commands in %q", word)
		}
	}
	if since > inputs {
		return 0, false, fmt.Errorf("new=%d: the number of input commands before it is %d", since, inputs)
	}
	return since, true, nil
}
