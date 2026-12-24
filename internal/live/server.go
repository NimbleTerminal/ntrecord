package live

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"nimbleterminal.dev/ntrecord/internal/record"
)

// ServerOptions configures a Server.
type ServerOptions struct {
	KeyframeEvery   time.Duration // periodic keyframes; 0 disables them
	ExitWithProgram bool          // stop serving when the program exits (after Linger)
	// Linger is how long, with ExitWithProgram, the server keeps answering
	// after the program exits (its last screen, its exit) before it closes.
	Linger time.Duration
	// Settle is how long input ops wait at most for the screen to settle
	// before answering, unless a request says otherwise; nil means 1s.
	Settle    *time.Duration
	SessionID string
	Program   []string
	Version   string // ntrecord's
}

// Server serves the control protocol for one Session on a Unix socket.
type Server struct {
	s        *record.Session
	dir      string
	opt      ServerOptions
	ln       net.Listener
	socket   string
	sockInfo os.FileInfo // the socket file we made, to remove only that
	log      *Log
	started  time.Time

	ctx    context.Context
	cancel context.CancelFunc
	stop   chan struct{}

	connMu   sync.Mutex
	conns    map[net.Conn]struct{}
	nextConn int
	closing  bool // Close has begun, so Serve must not start
	wg       sync.WaitGroup

	stopOnce, closeOnce sync.Once
	keyframes           *keyframer

	// subscribe is how waits subscribe to the session (tests replace it).
	subscribe func() (<-chan record.SessionEvent, func())
}

// Listen starts listening on socketPath (made 0600) for session s, whose
// artifacts go in dir.
func Listen(socketPath string, s *record.Session, dir string, opt ServerOptions) (*Server, error) {
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, err
	}
	// Remove the socket ourselves, and only while it is still ours: by the
	// time an old server closes, a new one may be listening at the same path.
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := os.Chmod(socketPath, 0o600); err != nil {
		ln.Close()
		os.Remove(socketPath)
		return nil, err
	}
	sockInfo, err := os.Lstat(socketPath)
	if err != nil {
		ln.Close()
		return nil, err
	}
	log, err := OpenLog(filepath.Join(dir, "control.jsonl"))
	if err != nil {
		ln.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	sv := &Server{s: s, dir: dir, opt: opt, ln: ln, socket: socketPath, sockInfo: sockInfo, log: log, started: time.Now(),
		ctx: ctx, cancel: cancel, stop: make(chan struct{}), conns: map[net.Conn]struct{}{}}
	sv.keyframes = newKeyframer(dir)
	sv.subscribe = s.Subscribe
	return sv, nil
}

// Serve accepts connections until ctx ends, a client sends stop, or (with
// ExitWithProgram) Linger after the program exits. Then it closes the server.
func (sv *Server) Serve(ctx context.Context) error {
	sv.connMu.Lock()
	if sv.closing {
		sv.connMu.Unlock()
		return nil
	}
	sv.wg.Add(1) // the accept loop: connections are added while it holds a count
	sv.connMu.Unlock()
	go func() {
		defer sv.wg.Done()
		for {
			conn, err := sv.ln.Accept()
			if err != nil {
				return
			}
			sv.connMu.Lock()
			sv.nextConn++
			id := sv.nextConn
			sv.conns[conn] = struct{}{}
			sv.connMu.Unlock()
			sv.wg.Add(1)
			go sv.handle(conn, id)
		}
	}()
	var exited <-chan struct{}
	if sv.opt.ExitWithProgram {
		exited = sv.s.Done()
	}
	var linger <-chan time.Time // set once the program exits, with a Linger
	var tick <-chan time.Time
	if sv.opt.KeyframeEvery > 0 {
		t := time.NewTicker(sv.opt.KeyframeEvery)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case <-ctx.Done():
			// End the program first, so streams can deliver its exit.
			sv.s.Stop(0)
			return sv.Close()
		case <-sv.stop:
			return sv.Close()
		case <-exited:
			if sv.opt.Linger <= 0 {
				return sv.Close()
			}
			exited = nil
			linger = time.After(sv.opt.Linger)
		case <-linger:
			return sv.Close()
		case <-sv.ctx.Done():
			return nil
		case <-tick:
			sv.keyframes.periodic(sv.s)
		}
	}
}

// Close stops accepting, lets requests already in flight answer, ends every
// connection, closes the log and removes the socket. It does not stop the
// program: that is the stop op's, or the caller's, job.
func (sv *Server) Close() error {
	var err error
	sv.closeOnce.Do(func() {
		sv.connMu.Lock()
		sv.closing = true // from here on nothing starts that wg.Wait could miss
		sv.connMu.Unlock()
		sv.cancel() // waits and streams end; idle connections close
		err = sv.ln.Close()
		if fi, e := os.Lstat(sv.socket); e == nil && os.SameFile(fi, sv.sockInfo) {
			os.Remove(sv.socket)
		}
		done := make(chan struct{})
		go func() { sv.wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(closeGrace):
		}
		sv.connMu.Lock()
		for c := range sv.conns {
			c.Close()
		}
		sv.connMu.Unlock()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		err = errors.Join(err, sv.log.Close())
	})
	return err
}

// closeGrace is how long Close lets in-flight requests (a stop that is
// hanging the program up, say) finish and answer.
const closeGrace = 5 * time.Second

// peerPoll is how often a client that has shut its sending side is checked
// for having left.
const peerPoll = 50 * time.Millisecond

func (sv *Server) requestStop() { sv.stopOnce.Do(func() { close(sv.stop) }) }

func (sv *Server) handle(conn net.Conn, id int) {
	defer sv.wg.Done()
	defer func() {
		conn.Close()
		sv.connMu.Lock()
		delete(sv.conns, conn)
		sv.connMu.Unlock()
	}()
	ctx, cancel := context.WithCancel(sv.ctx)
	defer cancel()
	gone := make(chan struct{}) // closed when the client goes away
	type request struct {
		line    []byte
		tooLong bool
	}
	lines := make(chan request, 16)
	go func() {
		defer close(gone)
		defer cancel() // abandon what the client was waiting for
		rd := bufio.NewReaderSize(conn, 64*1024)
		var err error
		for {
			var r request
			if r.line, r.tooLong, err = readRequest(rd); err != nil {
				break
			}
			select {
			case lines <- r:
			case <-ctx.Done():
				return
			}
		}
		close(lines)
		if err != io.EOF {
			return
		}
		// The end of input is not the client leaving: a one-shot client
		// (printf … | nc -U) shuts its sending side and reads the answers.
		tick := time.NewTicker(peerPoll)
		defer tick.Stop()
		for !peerGone(conn) {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	w := bufio.NewWriter(conn)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for {
		var in request
		select {
		case l, ok := <-lines:
			if !ok {
				return
			}
			in = l
		case <-sv.ctx.Done():
			return // shutting down, and nothing is in flight here
		}
		var req Request
		var err error
		if in.tooLong {
			err = Errorf(CodeBadRequest, "request is longer than %d MiB", maxRequest>>20)
		} else {
			req, err = DecodeRequest(in.line)
		}
		if err != nil {
			var e *Error
			errors.As(err, &e)
			enc.Encode(Response{ID: req.ID, OK: false, Error: e})
			w.Flush()
			continue
		}
		if req.Op == "events" {
			sv.events(ctx, gone, w, req)
			return
		}
		resp := sv.dispatch(ctx, id, req)
		if req.Op == "stop" && resp.OK {
			defer sv.requestStop() // whether or not the client stays to hear it
		}
		select {
		case <-gone:
			return
		default: // answer, even if the server is shutting down meanwhile
		}
		enc.Encode(resp)
		if w.Flush() != nil || req.Op == "stop" && resp.OK {
			return
		}
	}
}

// events answers the request with the current revision, so the client knows
// it is subscribed, then streams session events to it: a rev event for every
// revision, in order, with the frame when asked for; a gap event for
// revisions no longer kept; and an exit event, after which the stream ends.
func (sv *Server) events(ctx context.Context, gone <-chan struct{}, w *bufio.Writer, req Request) {
	var a EventsArgs
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := req.Bind(&a); err != nil {
		var e *Error
		errors.As(err, &e)
		enc.Encode(Response{ID: req.ID, Error: e})
		w.Flush()
		return
	}
	if a.Since != nil && *a.Since > sv.s.Rev() {
		enc.Encode(Response{ID: req.ID, Error: Errorf(CodeBadRequest, "events: rev %d has not happened yet (now %d)", *a.Since, sv.s.Rev())})
		w.Flush()
		return
	}
	send := func(v any) bool { return enc.Encode(v) == nil && w.Flush() == nil }
	ch, unsub := sv.subscribe()
	defer func() { unsub() }()
	if !send(Response{ID: req.ID, OK: true, Result: RevResult{Rev: sv.s.Rev()}}) {
		return
	}
	var last uint64 // the last revision the client has
	if a.Since != nil {
		last = *a.Since
	} else { // a fresh client starts with the current revision, rev 0 included
		snap := sv.s.Latest()
		if !send(sv.revEvent(snap, a)) {
			return
		}
		last = snap.Rev
	}
	// catchUp sends every revision after last up to the current one.
	catchUp := func() bool {
		cur := sv.s.Rev()
		if cur <= last {
			return true
		}
		from := last + 1
		if oldest := sv.s.Oldest(); from < oldest {
			if !send(Event{Event: "gap", Rev: cur, T: sv.s.Elapsed().Seconds(), From: from, To: oldest - 1}) {
				return false
			}
			from = oldest
		}
		for r := from; r <= cur; r++ {
			snap, ok := sv.s.Snapshot(r)
			if !ok {
				if !send(Event{Event: "gap", Rev: cur, T: sv.s.Elapsed().Seconds(), From: r, To: r}) {
					return false
				}
				continue
			}
			if !send(sv.revEvent(snap, a)) {
				return false
			}
		}
		last = cur
		return true
	}
	exit := func() {
		catchUp()
		code, sig := ExitStatus(sv.s.ExitErr())
		send(Event{Event: "exit", Rev: sv.s.Rev(), T: sv.s.Elapsed().Seconds(), Exit: &code, Signal: sig})
	}
	if !catchUp() {
		return
	}
	for {
		select {
		case <-ctx.Done():
			select {
			case <-gone:
			case <-sv.s.Done(): // the server is closing because the program ended
				exit()
			default:
			}
			return
		case <-sv.s.Done():
			exit()
			return
		case e, ok := <-ch:
			switch {
			case !ok && isDone(sv.s.Done()):
				exit()
				return
			case !ok: // dropped for falling behind: history fills the hole
				unsub()
				ch, unsub = sv.subscribe()
				if !catchUp() {
					return
				}
			case e.Kind == "exit":
				exit()
				return
			case e.Kind == "rev" && e.Rev > last:
				if !catchUp() {
					return
				}
			}
		}
	}
}

// revEvent describes one revision, with its frame if the client asked.
func (sv *Server) revEvent(snap record.Snapshot, a EventsArgs) Event {
	ev := Event{Event: "rev", Rev: snap.Rev, T: snap.At.Seconds()}
	if a.Frames || a.Cells {
		st := snap.State
		cur := wireCursor(st.Cursor)
		ev.Lines, ev.Cursor, ev.Title, ev.AltScreen = nonNil(st.Lines), &cur, st.Title, st.AltScreen
		ev.Cols, ev.Rows = st.Cols, st.Rows
		if a.Cells {
			ev.Runs = wireRuns(st.Runs)
		}
	}
	return ev
}

func isDone(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// ExitStatus is a program's exit status and, if a signal ended it, that
// signal's name (KILL): the status is then 128 plus its number, as shells
// report it. It is -1 if err is not from a program's exit.
func ExitStatus(err error) (code int, signal string) {
	if err == nil {
		return 0, ""
	}
	var st interface{ Sys() any }
	if errors.As(err, &st) {
		if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), strings.TrimPrefix(unix.SignalName(ws.Signal()), "SIG")
		}
	}
	var ec interface{ ExitCode() int }
	if errors.As(err, &ec) {
		return ec.ExitCode(), ""
	}
	return -1, ""
}
