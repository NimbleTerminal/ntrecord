package live

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Client drives one session of "ntrecord live" over its socket. It is safe
// for concurrent use; calls take turns, because the protocol answers one
// request at a time on a connection.
//
// A call whose context ends before the answer abandons the request (the
// server stops waiting on its behalf) and closes the connection; the next
// call reconnects. Prefer an op's own timeout, such as WaitArgs.Timeout, to a
// context deadline: it answers with what the screen showed.
type Client struct {
	socket string

	turn chan struct{} // holds a token while a call has the connection
	done chan struct{} // closed by Close

	// Only the call whose turn it is sets conn and uses rd and next. mu lets
	// Close reach conn meanwhile.
	mu     sync.Mutex
	conn   net.Conn
	closed bool
	rd     *bufio.Reader
	next   int
}

// ErrClosed is returned by calls on a closed Client.
var ErrClosed = errors.New("ntrecord live: client is closed")

// Dial connects to the session listening on socket.
func Dial(ctx context.Context, socket string) (*Client, error) {
	c := &Client{socket: socket, turn: make(chan struct{}, 1), done: make(chan struct{})}
	if err := c.connect(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// ReadInfo reads the file "ntrecord live --info PATH" writes.
func ReadInfo(path string) (Info, error) {
	var info Info
	b, err := os.ReadFile(path)
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(b, &info); err != nil {
		return info, fmt.Errorf("ntrecord live: info file %s: %w", path, err)
	}
	if info.Socket == "" {
		return info, fmt.Errorf("ntrecord live: info file %s names no socket", path)
	}
	return info, nil
}

// DialInfo connects to the session described by an --info file, waiting
// until ctx ends for the file to appear and its socket to answer: a session
// started a moment ago, or an older file about to be replaced, is fine.
func DialInfo(ctx context.Context, path string) (*Client, error) {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		info, err := ReadInfo(path)
		if err == nil {
			var c *Client
			if c, err = Dial(ctx, info.Socket); err == nil {
				return c, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("ntrecord live: no session at %s: %w (last: %v)", path, ctx.Err(), err)
		case <-tick.C:
		}
	}
}

func (c *Client) connect(ctx context.Context) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return fmt.Errorf("ntrecord live: connect to %s: %w", c.socket, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		conn.Close()
		return ErrClosed
	}
	c.conn, c.rd = conn, bufio.NewReaderSize(conn, 64*1024)
	return nil
}

// drop closes the connection after a call went wrong; the next call
// reconnects.
func (c *Client) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		c.conn.Close()
	}
	c.conn = nil
}

// Close closes the connection, without waiting for calls in flight: they,
// and calls after Close, return ErrClosed.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	close(c.done)
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	return err
}

// encodeRequest makes one request line: args (a struct or map, or nil)
// become the top-level fields beside id and op.
func encodeRequest(id int, op string, args any) ([]byte, error) {
	fields := map[string]json.RawMessage{}
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &fields); err != nil {
			return nil, fmt.Errorf("ntrecord live: %s: arguments must be a JSON object", op)
		}
	}
	fields["id"], _ = json.Marshal(id)
	fields["op"], _ = json.Marshal(op)
	line, err := json.Marshal(fields)
	return append(line, '\n'), err
}

type response struct {
	ID     int             `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`
}

// Call sends any op with args and decodes its result into result (which may
// be nil). A refused request returns an *Error.
func (c *Client) Call(ctx context.Context, op string, args, result any) error {
	select {
	case c.turn <- struct{}{}:
		defer func() { <-c.turn }()
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return ErrClosed
	}
	c.mu.Lock()
	conn, closed := c.conn, c.closed
	c.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if conn == nil {
		if err := c.connect(ctx); err != nil {
			return err
		}
		c.mu.Lock()
		conn = c.conn
		c.mu.Unlock()
		if conn == nil {
			return ErrClosed
		}
	}
	c.next++
	line, err := encodeRequest(c.next, op, args)
	if err != nil {
		return err
	}
	conn.SetDeadline(time.Time{})
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	defer func() {
		if !stop() { // it ran, or is about to: the deadline would hit the next call
			c.drop()
		}
	}()
	var raw []byte
	if _, err = conn.Write(line); err == nil {
		raw, err = c.rd.ReadBytes('\n')
	}
	if err != nil {
		c.drop()
		select {
		case <-c.done:
			return ErrClosed
		default:
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ntrecord live: %s: %w", op, err)
	}
	var resp response
	if err := json.Unmarshal(raw, &resp); err != nil || resp.ID != c.next {
		c.drop()
		return fmt.Errorf("ntrecord live: %s: bad response %q", op, raw)
	}
	if !resp.OK {
		if resp.Error == nil {
			return &Error{Code: CodeInternal, Message: "refused without a reason"}
		}
		return resp.Error
	}
	if result != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, result); err != nil {
			return fmt.Errorf("ntrecord live: %s: decoding the result: %w", op, err)
		}
	}
	return nil
}

func call[T any](c *Client, ctx context.Context, op string, args any) (T, error) {
	var r T
	err := c.Call(ctx, op, args, &r)
	return r, err
}

// abs makes a path relative to this process, since the server writes it.
func abs(p string) (string, error) {
	if p == "" || filepath.IsAbs(p) {
		return p, nil
	}
	return filepath.Abs(p)
}

// Hello describes the session.
func (c *Client) Hello(ctx context.Context) (HelloResult, error) {
	return call[HelloResult](c, ctx, "hello", nil)
}

// Screen reads the screen (or one row, or a region), now or at a kept revision.
func (c *Client) Screen(ctx context.Context, a ScreenArgs) (ScreenResult, error) {
	return call[ScreenResult](c, ctx, "screen", a)
}

// Diff lists the rows changed since a revision.
func (c *Client) Diff(ctx context.Context, a DiffArgs) (DiffResult, error) {
	return call[DiffResult](c, ctx, "diff", a)
}

// Scrollback reads history above the screen.
func (c *Client) Scrollback(ctx context.Context, a ScrollbackArgs) (ScrollbackResult, error) {
	return call[ScrollbackResult](c, ctx, "scrollback", a)
}

// Shot writes a PNG of the screen. A relative Path is relative to this
// process; with no Path the server picks one in the session directory.
func (c *Client) Shot(ctx context.Context, a ShotArgs) (ShotResult, error) {
	var err error
	if a.Path, err = abs(a.Path); err != nil {
		return ShotResult{}, err
	}
	return call[ShotResult](c, ctx, "shot", a)
}

// Images lists the Kitty images on screen.
func (c *Client) Images(ctx context.Context) ([]Image, error) {
	r, err := call[ImagesResult](c, ctx, "images", nil)
	return r.Images, err
}

// Status lists the program statuses (OSC 7501).
func (c *Client) Status(ctx context.Context) ([]Status, error) {
	r, err := call[StatusResult](c, ctx, "status", nil)
	return r.Statuses, err
}

// Key sends key presses, by name or chord ("Down", "Ctrl+C"). An unknown
// name sends nothing.
func (c *Client) Key(ctx context.Context, a KeyArgs) (RevResult, error) {
	return call[RevResult](c, ctx, "key", a)
}

// Type types text, as keys.
func (c *Client) Type(ctx context.Context, a TypeArgs) (RevResult, error) {
	return call[RevResult](c, ctx, "type", a)
}

// Paste pastes text (bracketed when the program asks for it).
func (c *Client) Paste(ctx context.Context, a PasteArgs) (RevResult, error) {
	return call[RevResult](c, ctx, "paste", a)
}

// Mouse sends a mouse event, if the program has turned mouse reporting on.
func (c *Client) Mouse(ctx context.Context, a MouseArgs) (RevResult, error) {
	return call[RevResult](c, ctx, "mouse", a)
}

// Resize resizes the terminal; the program gets SIGWINCH.
func (c *Client) Resize(ctx context.Context, a ResizeArgs) (RevResult, error) {
	return call[RevResult](c, ctx, "resize", a)
}

// Wait waits for text, a quiet screen, a status or the program's exit. It
// fails with CodeTimeout or CodeExited when that comes first.
func (c *Client) Wait(ctx context.Context, a WaitArgs) (WaitResult, error) {
	return call[WaitResult](c, ctx, "wait", a)
}

// Mark puts a labelled marker in the recording.
func (c *Client) Mark(ctx context.Context, a MarkArgs) (RevResult, error) {
	return call[RevResult](c, ctx, "mark", a)
}

// Keyframe writes a keyframe of the screen.
func (c *Client) Keyframe(ctx context.Context) (KeyframeResult, error) {
	return call[KeyframeResult](c, ctx, "keyframe", nil)
}

// Export writes the session so far as a tape. A relative Path is relative
// to this process.
func (c *Client) Export(ctx context.Context, a ExportArgs) (ExportResult, error) {
	var err error
	if a.Path, err = abs(a.Path); err != nil {
		return ExportResult{}, err
	}
	return call[ExportResult](c, ctx, "export", a)
}

// Stop ends the program (with a signal first, if given) and the session.
func (c *Client) Stop(ctx context.Context, a StopArgs) (StopResult, error) {
	return call[StopResult](c, ctx, "stop", a)
}

// Events is a stream of session events on a connection of its own.
type Events struct {
	ctx   context.Context
	conn  net.Conn
	rd    *bufio.Reader
	stop  func() bool
	first *Event
}

// Events subscribes to the session's events: a rev event for every revision
// (with the frame, if asked), gap events for revisions no longer kept, and
// an exit event, after which Next returns io.EOF. A refused request returns
// an *Error. Ending ctx ends the stream.
func (c *Client) Events(ctx context.Context, a EventsArgs) (*Events, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return nil, fmt.Errorf("ntrecord live: connect to %s: %w", c.socket, err)
	}
	line, err := encodeRequest(1, "events", a)
	if err == nil {
		_, err = conn.Write(line)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	e := &Events{ctx: ctx, conn: conn, rd: bufio.NewReaderSize(conn, 64*1024)}
	e.stop = context.AfterFunc(ctx, func() { conn.Close() })
	raw, err := e.rd.ReadBytes('\n')
	if err != nil {
		e.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("ntrecord live: events: %w", err)
	}
	// The first line is an error response if the request was refused.
	var probe struct {
		OK    *bool  `json:"ok"`
		Error *Error `json:"error"`
	}
	if json.Unmarshal(raw, &probe) == nil && probe.OK != nil && !*probe.OK {
		e.Close()
		if probe.Error == nil {
			return nil, &Error{Code: CodeInternal, Message: "refused without a reason"}
		}
		return nil, probe.Error
	}
	var first Event
	if err := json.Unmarshal(raw, &first); err != nil {
		e.Close()
		return nil, fmt.Errorf("ntrecord live: events: bad event %q", raw)
	}
	e.first = &first
	return e, nil
}

// Next returns the next event, waiting for it. After the exit event, and
// when the server ends the stream, it returns io.EOF.
func (e *Events) Next() (Event, error) {
	if e.first != nil {
		ev := *e.first
		e.first = nil
		return ev, nil
	}
	raw, err := e.rd.ReadBytes('\n')
	if err != nil {
		if e.ctx.Err() != nil {
			return Event{}, e.ctx.Err()
		}
		if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
			return Event{}, io.EOF
		}
		return Event{}, err
	}
	var ev Event
	if err := json.Unmarshal(raw, &ev); err != nil {
		return Event{}, fmt.Errorf("ntrecord live: events: bad event %q", raw)
	}
	return ev, nil
}

// Close ends the stream.
func (e *Events) Close() error {
	e.stop()
	return e.conn.Close()
}
