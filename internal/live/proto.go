// Package live is ntrecord's control plane: a local socket through which
// another process drives a running program and observes its screen, while the
// session is recorded. The protocol is newline-delimited JSON, "ntrecord.live/v1".
package live

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"nimbleterminal.dev/ntrecord/render"
)

// Protocol names this protocol and its version.
const Protocol = "ntrecord.live/v1"

// Error codes.
const (
	CodeTimeout    = "timeout"
	CodeExited     = "exited"
	CodeBadRequest = "bad_request"
	CodeUnknownKey = "unknown_key"
	CodeRevExpired = "rev_expired"
	CodeReadOnly   = "read_only"
	CodeMouseOff   = "mouse_off"
	CodeInternal   = "internal"
)

// Request is one line from a client: an id, an op and the op's arguments as
// the other top-level fields.
type Request struct {
	ID  int    `json:"id"`
	Op  string `json:"op"`
	raw []byte
}

// Response answers one Request.
type Response struct {
	ID     int    `json:"id"`
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  *Error `json:"error,omitempty"`
}

// Error is a failed request: a stable code and a message written for whoever
// reads it, agent or person.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Errorf makes an *Error.
func Errorf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// DecodeRequest parses one request line. An unknown op is not an error here.
func DecodeRequest(line []byte) (Request, error) {
	var r Request
	if err := json.Unmarshal(line, &r); err != nil {
		return Request{}, Errorf(CodeBadRequest, "request is not a JSON object: %v", err)
	}
	if r.Op == "" {
		return Request{}, Errorf(CodeBadRequest, "request has no op")
	}
	r.raw = append([]byte(nil), line...)
	return r, nil
}

// Args returns the request's arguments: its fields other than id and op.
func (r Request) Args() json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(r.raw, &m) != nil {
		return nil
	}
	delete(m, "id")
	delete(m, "op")
	if len(m) == 0 {
		return nil
	}
	b, _ := json.Marshal(m)
	return b
}

// Bind decodes the arguments into v strictly: an unknown field is an error.
func (r Request) Bind(v any) error {
	args := r.Args()
	if args == nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return Errorf(CodeBadRequest, "%s: %v", r.Op, err)
	}
	return nil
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

// Region is a rectangle of cells; Rows or Cols of 0 extend to the edge.
type Region struct {
	Row  int `json:"row"`
	Col  int `json:"col"`
	Rows int `json:"rows,omitempty"`
	Cols int `json:"cols,omitempty"`
}

type HelloResult struct {
	Protocol    string    `json:"protocol"`
	Session     string    `json:"session"`
	Program     []string  `json:"program"`
	Cols        int       `json:"cols"`
	Rows        int       `json:"rows"`
	Started     time.Time `json:"started"`
	Interactive bool      `json:"interactive"`
}

type ScreenArgs struct {
	Rev    *uint64 `json:"rev,omitempty"`   // a past revision, while it is kept
	Scope  string  `json:"scope,omitempty"` // Screen (default) or Line
	Region *Region `json:"region,omitempty"`
	Cells  bool    `json:"cells,omitempty"`
}

type ScreenResult struct {
	Rev       uint64         `json:"rev"`
	Lines     []string       `json:"lines"`
	Runs      [][]render.Run `json:"runs,omitempty"`
	Cursor    render.Cursor  `json:"cursor"`
	Title     string         `json:"title"`
	AltScreen bool           `json:"alt_screen"`
	Cols      int            `json:"cols"`
	Rows      int            `json:"rows"`
}

type DiffArgs struct {
	Since uint64 `json:"since"`
}

type DiffResult struct {
	Rev     uint64         `json:"rev"`
	Changed map[int]string `json:"changed"`
}

type KeyArgs struct {
	Keys     []string `json:"keys"`
	Repeat   int      `json:"repeat,omitempty"`
	Interval Duration `json:"interval,omitempty"`
}

type TypeArgs struct {
	Text     string   `json:"text"`
	Interval Duration `json:"interval,omitempty"`
}

type PasteArgs struct {
	Text string `json:"text"`
}

type MouseArgs struct {
	Action string `json:"action"`
	Row    int    `json:"row"`
	Col    int    `json:"col"`
	Button int    `json:"button,omitempty"`
	Delta  int    `json:"delta,omitempty"`
}

type StatusMatch struct {
	State string `json:"state,omitempty"`
	App   string `json:"app,omitempty"`
	ID    string `json:"id,omitempty"`
	Kind  string `json:"kind,omitempty"`
}

type WaitArgs struct {
	Text    string       `json:"text,omitempty"`
	Scope   string       `json:"scope,omitempty"`
	Region  *Region      `json:"region,omitempty"`
	Stable  Duration     `json:"stable,omitempty"`
	Status  *StatusMatch `json:"status,omitempty"`
	Exit    bool         `json:"exit,omitempty"`
	Timeout Duration     `json:"timeout,omitempty"`
}

type WaitResult struct {
	Rev     uint64 `json:"rev"`
	Matched string `json:"matched,omitempty"`
	Exit    *int   `json:"exit,omitempty"`
}

// RevResult answers an input op: the revision once the input was queued.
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
	Total int            `json:"total"` // rows of history kept
	From  int            `json:"from"`
	Lines []string       `json:"lines"`
	Runs  [][]render.Run `json:"runs,omitempty"`
}

type ResizeArgs struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

type EventsArgs struct {
	Since  *uint64 `json:"since,omitempty"`  // replay every revision after this one; omitted: from now
	Frames bool    `json:"frames,omitempty"` // rev events carry lines, cursor, title
	Cells  bool    `json:"cells,omitempty"`  // and style runs (implies frames)
}

// Event is one line of an events stream.
type Event struct {
	Event string  `json:"event"` // rev, gap, exit
	Rev   uint64  `json:"rev"`   // gap: the current revision
	T     float64 `json:"t"`
	Exit  *int    `json:"exit,omitempty"`
	// gap: revisions From..To are no longer kept and were not sent.
	From uint64 `json:"from,omitempty"`
	To   uint64 `json:"to,omitempty"`
	// rev with frames or cells: the screen as that revision made it.
	Lines     []string       `json:"lines,omitempty"`
	Runs      [][]render.Run `json:"runs,omitempty"`
	Cursor    *render.Cursor `json:"cursor,omitempty"`
	Title     string         `json:"title,omitempty"`
	AltScreen bool           `json:"alt_screen,omitempty"`
	Cols      int            `json:"cols,omitempty"`
	Rows      int            `json:"rows,omitempty"`
}

type ExportArgs struct {
	Format string `json:"format,omitempty"` // tape
	Path   string `json:"path"`
}

type StopArgs struct {
	Signal string `json:"signal,omitempty"`
}

type StopResult struct {
	Exit  *int   `json:"exit,omitempty"`
	Error string `json:"error,omitempty"`
}
