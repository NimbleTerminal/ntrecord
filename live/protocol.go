// Package live is the client side of ntrecord's control plane: the protocol
// ("ntrecord.live/v1", newline-delimited JSON over a local Unix socket) and a
// Client that drives a program running under "ntrecord live". It needs no cgo:
// any Go program can use it, while the session's terminal engine runs in the
// ntrecord process.
package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Protocol names this protocol and its version.
const Protocol = "ntrecord.live/v1"

// Error codes.
const (
	CodeTimeout    = "timeout"     // a wait ran out of time
	CodeExited     = "exited"      // the program exited (before a wait matched, or before input)
	CodeBadRequest = "bad_request" // the request was malformed or not possible
	CodeUnknownKey = "unknown_key" // a key name was not recognized; nothing was sent
	CodeRevExpired = "rev_expired" // the revision is no longer kept
	CodeReadOnly   = "read_only"   // a person drives this session; input is refused
	CodeMouseOff   = "mouse_off"   // the program has not enabled mouse reporting
	CodeInternal   = "internal"    // the server failed
)

// Error is a failed request: a stable code and a message written for whoever
// reads it, agent or person.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// ErrorCode returns the protocol error code in err's chain, or "".
func ErrorCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Info is what "ntrecord live --info PATH" writes once the server is ready.
type Info struct {
	Socket  string `json:"socket"`
	PID     int    `json:"pid"`
	Dir     string `json:"dir"`
	Session string `json:"session"`
}

// Cursor is the cursor's cell and whether it is shown.
type Cursor struct {
	Row     int  `json:"row"`
	Col     int  `json:"col"`
	Visible bool `json:"visible"`
}

// Color is a palette index or a "#rrggbb" color; a nil *Color is the
// terminal's default.
type Color struct {
	Idx *int   `json:"idx,omitempty"`
	RGB string `json:"rgb,omitempty"`
}

// Style is a cell's colors and attributes.
type Style struct {
	FG            *Color `json:"fg,omitempty"`
	BG            *Color `json:"bg,omitempty"`
	Bold          bool   `json:"bold,omitempty"`
	Faint         bool   `json:"faint,omitempty"`
	Italic        bool   `json:"italic,omitempty"`
	Underline     bool   `json:"underline,omitempty"`
	Blink         bool   `json:"blink,omitempty"`
	Inverse       bool   `json:"inverse,omitempty"`
	Invisible     bool   `json:"invisible,omitempty"`
	Strikethrough bool   `json:"strikethrough,omitempty"`
}

// Run is a stretch of cells in one row with one style. Image is the id of
// the Kitty image the cells show through Unicode placeholders; their text is
// blank.
type Run struct {
	Col   int    `json:"col"`
	Len   int    `json:"len"`
	Text  string `json:"text"`
	Style Style  `json:"style"`
	Image uint32 `json:"image,omitempty"`
}

// Image is a Kitty image on screen. A Virtual image is shown through
// Unicode placeholder cells; Row, Col, Rows and Cols bound those cells.
type Image struct {
	ID          uint32 `json:"id"`
	Row         int    `json:"row"`
	Col         int    `json:"col"`
	Rows        int    `json:"rows"`
	Cols        int    `json:"cols"`
	PixelWidth  int    `json:"pixel_width"`
	PixelHeight int    `json:"pixel_height"`
	Hash        string `json:"hash"`
	Virtual     bool   `json:"virtual,omitempty"`
}

// Status is a program status reported with OSC 7501.
type Status struct {
	ID       string `json:"id,omitempty"`
	State    string `json:"state,omitempty"`
	Kind     string `json:"kind,omitempty"`
	App      string `json:"app,omitempty"`
	Title    string `json:"title,omitempty"`
	Message  string `json:"message,omitempty"`
	Progress *int   `json:"progress,omitempty"` // 0 to 100; absent when the program gave none
}

type ImagesResult struct {
	Images []Image `json:"images"`
}

type StatusResult struct {
	Statuses []Status `json:"statuses"`
}

// Duration is a time.Duration written as a Go duration string, like "300ms".
type Duration time.Duration

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New(`duration must be a string such as "300ms" or "5s"`)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// For makes the *Duration that optional limits take: Timeout: live.For(5*time.Second).
func For(d time.Duration) *Duration { v := Duration(d); return &v }

// Region is a rectangle of cells; Rows or Cols of 0 extend to the edge.
type Region struct {
	Row  int `json:"row"`
	Col  int `json:"col"`
	Rows int `json:"rows,omitempty"`
	Cols int `json:"cols,omitempty"`
}

type HelloResult struct {
	Protocol    string    `json:"protocol"`
	Version     string    `json:"ntrecord"` // the server's version: a session can outlive an upgrade
	Session     string    `json:"session"`
	Program     []string  `json:"program"`
	Cols        int       `json:"cols"`
	Rows        int       `json:"rows"`
	Started     time.Time `json:"started"`
	Interactive bool      `json:"interactive"`
}

type ScreenArgs struct {
	Rev    *uint64 `json:"rev,omitempty"`   // a past revision, while it is kept
	Scope  string  `json:"scope,omitempty"` // Screen (default) or Line (the cursor's; takes no region)
	Region *Region `json:"region,omitempty"`
	Cells  bool    `json:"cells,omitempty"`
}

type ScreenResult struct {
	Rev       uint64   `json:"rev"`
	Lines     []string `json:"lines"`
	Runs      [][]Run  `json:"runs,omitempty"`
	Cursor    Cursor   `json:"cursor"`
	Title     string   `json:"title"`
	AltScreen bool     `json:"alt_screen"`
	Cols      int      `json:"cols"`
	Rows      int      `json:"rows"`
	Images    int      `json:"images,omitempty"` // Kitty images now on screen, which Lines can't show; not for a past Rev
}

// ImagesNote tells a reader of a screen's text that n images are missing from
// it. "" for none.
func ImagesNote(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 image on screen is not in this text; see it with: ntrecord ctl shot"
	}
	return fmt.Sprintf("%d images on screen are not in this text; see them with: ntrecord ctl shot", n)
}

type DiffArgs struct {
	Since uint64 `json:"since"`
}

type DiffResult struct {
	Rev     uint64         `json:"rev"`
	Changed map[int]string `json:"changed"`
	Full    bool           `json:"full,omitempty"` // since is no longer kept: changed holds every row
}

type KeyArgs struct {
	Keys     []string  `json:"keys"`
	Repeat   int       `json:"repeat,omitempty"`
	Interval Duration  `json:"interval,omitempty"`
	Settle   *Duration `json:"settle,omitempty"` // the longest to wait for the screen to settle; "0s" answers at once; omitted: the session's default (1s)
}

type TypeArgs struct {
	Text     string    `json:"text"`
	Interval Duration  `json:"interval,omitempty"`
	Settle   *Duration `json:"settle,omitempty"` // the longest to wait for the screen to settle; "0s" answers at once; omitted: the session's default (1s)
}

type PasteArgs struct {
	Text   string    `json:"text"`
	Settle *Duration `json:"settle,omitempty"` // the longest to wait for the screen to settle; "0s" answers at once; omitted: the session's default (1s)
}

type MouseArgs struct {
	Action string    `json:"action"`
	Row    int       `json:"row"`
	Col    int       `json:"col"`
	Button int       `json:"button,omitempty"`
	Delta  int       `json:"delta,omitempty"`
	Settle *Duration `json:"settle,omitempty"` // the longest to wait for the screen to settle; "0s" answers at once; omitted: the session's default (1s)
}

type StatusMatch struct {
	State string `json:"state,omitempty"`
	App   string `json:"app,omitempty"`
	ID    string `json:"id,omitempty"`
	Kind  string `json:"kind,omitempty"`
}

type WaitArgs struct {
	Text    string       `json:"text,omitempty"`
	Scope   string       `json:"scope,omitempty"`  // with text
	Region  *Region      `json:"region,omitempty"` // with text
	After   *uint64      `json:"after,omitempty"`  // with text or status: match only text that appeared, or a status that changed, after this revision; any past one will do
	Stable  Duration     `json:"stable,omitempty"`
	Status  *StatusMatch `json:"status,omitempty"`
	Exit    bool         `json:"exit,omitempty"`
	Timeout *Duration    `json:"timeout,omitempty"` // omitted: 30s; "0s" looks once
}

type WaitResult struct {
	Rev     uint64 `json:"rev"`
	Matched string `json:"matched,omitempty"`
	Exit    *int   `json:"exit,omitempty"`   // 128+N when signal N ended the program, as shells report it
	Signal  string `json:"signal,omitempty"` // that signal, such as KILL
}

// InputResult answers an input op: the revision once the screen settled (or
// the settle limit passed), and the one from before the input was sent, for
// WaitArgs.After.
type InputResult struct {
	Rev    uint64 `json:"rev"`
	Before uint64 `json:"before"`
}

// RevResult names the current revision.
type RevResult struct {
	Rev uint64 `json:"rev"`
}

type ShotArgs struct {
	Path string `json:"path,omitempty"`
}

type ShotResult struct {
	Path string `json:"path,omitempty"`
	PNG  []byte `json:"png,omitempty"`
}

type MarkArgs struct {
	Note string `json:"note"`
}

type KeyframeResult struct {
	Path string `json:"path"`
	Rev  uint64 `json:"rev"`
}

type ScrollbackArgs struct {
	From  *int `json:"from,omitempty"`  // 0 is the oldest row kept; omitted: the rows nearest the screen
	Count *int `json:"count,omitempty"` // default 100, at most 10000
	Cells bool `json:"cells,omitempty"`
}

type ScrollbackResult struct {
	Total int      `json:"total"` // rows of history kept
	From  int      `json:"from"`
	Lines []string `json:"lines"`
	Runs  [][]Run  `json:"runs,omitempty"`
}

type ResizeArgs struct {
	Cols   int       `json:"cols"`
	Rows   int       `json:"rows"`
	Settle *Duration `json:"settle,omitempty"` // the longest to wait for the screen to settle; "0s" answers at once; omitted: the session's default (1s)
}

type EventsArgs struct {
	Since  *uint64 `json:"since,omitempty"`  // replay every revision after this one; omitted: from now
	Frames bool    `json:"frames,omitempty"` // rev events carry lines, cursor, title
	Cells  bool    `json:"cells,omitempty"`  // and style runs (implies frames)
}

// Event is one line of an events stream, after the response to the request
// (a RevResult: the revision current when the subscription began).
type Event struct {
	Event string  `json:"event"` // rev, gap, exit
	Rev   uint64  `json:"rev"`   // gap: the current revision
	T     float64 `json:"t"`
	// exit: as in WaitResult.
	Exit   *int   `json:"exit,omitempty"`
	Signal string `json:"signal,omitempty"`
	// gap: revisions From..To are no longer kept and were not sent.
	From uint64 `json:"from,omitempty"`
	To   uint64 `json:"to,omitempty"`
	// rev with frames or cells: the screen as that revision made it.
	Lines     []string `json:"lines,omitempty"`
	Runs      [][]Run  `json:"runs,omitempty"`
	Cursor    *Cursor  `json:"cursor,omitempty"`
	Title     string   `json:"title,omitempty"`
	AltScreen bool     `json:"alt_screen,omitempty"`
	Cols      int      `json:"cols,omitempty"`
	Rows      int      `json:"rows,omitempty"`
}

type ExportArgs struct {
	Format string `json:"format,omitempty"` // tape
	Path   string `json:"path"`
}

type ExportResult struct {
	Path string `json:"path"`
}

type StopArgs struct {
	Signal string `json:"signal,omitempty"`
}

type StopResult struct {
	Exit *int `json:"exit,omitempty"` // as in WaitResult
	// Stopped is set when the program was still running and stop ended it,
	// with Signal: HUP (the terminal closing) unless another was asked for.
	// Its exit then comes from that signal and is not an error. Unset, Exit
	// and Signal are the program's own, from before stop.
	Stopped bool   `json:"stopped,omitempty"`
	Signal  string `json:"signal,omitempty"`
	// Error is a failure to stop or to finish the recording, or the program's
	// own failure when it had exited before stop.
	Error string `json:"error,omitempty"`
}
