package record

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"nimbleterminal.dev/ntrecord/asciicast"
	"nimbleterminal.dev/ntrecord/internal/renderconfig"
	"nimbleterminal.dev/ntrecord/internal/tape"
	"nimbleterminal.dev/ntrecord/render"
)

// SessionOptions configures a live session.
type SessionOptions struct {
	Config  tape.Config // size, theme and fonts, as for record
	Command []string
	Dir     string    // session.cast is written here
	Input   io.Reader // non-nil: a person drives the program from this terminal
	Output  io.Writer // that person's terminal, mirrored
}

// SessionEvent is published to subscribers: "rev" when what is visible changed,
// "exit" once the program has exited and its output has been drained.
type SessionEvent struct {
	Kind    string
	Rev     uint64
	At      time.Duration
	ExitErr error
}

// Snapshot is the visible state as it was when a revision was made.
type Snapshot struct {
	Rev   uint64
	At    time.Duration
	State render.VisibleState
	// RowRevs holds, for each of State.Lines, the revision that made its text.
	// Rows that scrolled or were redrawn elsewhere keep theirs.
	RowRevs []uint64
	// StatusRevs holds the revision each of State.Statuses is from, by id.
	StatusRevs map[string]uint64
}

// historySize is how many revisions' snapshots a session keeps.
const historySize = 256

// Snapshot returns the snapshot made for rev, if it is still kept. Snapshots
// outlive Stop.
func (s *Session) Snapshot(rev uint64) (Snapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.history) - 1; i >= 0; i-- {
		if s.history[i].Rev == rev {
			return s.history[i], true
		}
	}
	return Snapshot{}, false
}

// Latest returns the snapshot of the current revision.
func (s *Session) Latest() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.history[len(s.history)-1]
}

// Oldest returns the oldest revision still kept.
func (s *Session) Oldest() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.history[0].Rev
}

// ErrSessionEnded is returned by View and Encode once the session has stopped.
var ErrSessionEnded = errors.New("the session has ended")

// ErrProgramExited is returned when sending input to a program that has exited.
var ErrProgramExited = errors.New("the program has exited")

// subscriberBuffer is how many events a subscriber may fall behind before it is dropped.
const subscriberBuffer = 64

// Session is a program on a PTY with a live screen model, driven and observed
// through its methods instead of a tape. Every visible change bumps Rev.
type Session struct {
	mu      sync.Mutex // guards r, rev, hash, cast and closed: one user of the screen at a time
	closed  bool       // the renderer has been released
	r       *render.Renderer
	rev     uint64
	hash    uint64
	history []Snapshot // the last historySize revisions, oldest first
	above   int        // rows of history above the screen at the last of them
	cast    *asciicast.Writer

	prog       *program
	cleanupEnv func()
	castFile   *os.File
	start      time.Time
	output     io.Writer
	writes     chan []byte
	mirror     chan []byte   // output for the person's terminal; nil without one
	mirrorRest []byte        // output after mirror's, from the program's last moments; the loop's until it closes mirror
	mirrorDone chan struct{} // the person's terminal has all the output

	subMu   sync.Mutex
	subs    map[int]chan SessionEvent
	nextSub int

	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{} // the program exited and its output was drained
	loopDone chan struct{}
	ptyHeld  bool // the program left a job that keeps the PTY open; read after done
	stopOnce sync.Once
	stopErr  error
	// Set by Stop: whether the program was still running (Stop ended it),
	// and Stop's error without the program's exit.
	endedByStop bool
	finishErr   error
}

// StartSession starts the program and begins recording to o.Dir/session.cast.
func StartSession(parent context.Context, o SessionOptions) (*Session, error) {
	r, err := render.New(renderconfig.FromTape(o.Config))
	if err != nil {
		return nil, err
	}
	env, cleanupEnv, err := prepareEnv(o.Config)
	if err != nil {
		r.Close()
		return nil, err
	}
	// The recording holds every keystroke, passwords typed at a no-echo
	// prompt included: keep it to its owner.
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		cleanupEnv()
		r.Close()
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(o.Dir, "session.cast"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err == nil {
		err = f.Chmod(0o600) // a reused directory may hold an older, readable cast
	}
	if err != nil {
		cleanupEnv()
		r.Close()
		return nil, err
	}
	cast, err := asciicast.NewWriter(f, asciicast.Terminal{Cols: r.Cols, Rows: r.Rows})
	if err != nil {
		f.Close()
		cleanupEnv()
		r.Close()
		return nil, err
	}
	prog, err := startProgram(o.Config, env, o.Command, r.Cols, r.Rows, r.Width, r.Height)
	if err != nil {
		f.Close()
		cleanupEnv()
		r.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Session{
		r: r, cast: cast, prog: prog, cleanupEnv: cleanupEnv, castFile: f, start: time.Now(),
		output: o.Output, writes: make(chan []byte, 256), subs: map[int]chan SessionEvent{},
		ctx: ctx, cancel: cancel, done: make(chan struct{}), loopDone: make(chan struct{}),
		mirrorDone: make(chan struct{}),
	}
	if o.Output != nil {
		s.mirror = make(chan []byte, 64)
		go s.forwardOutput()
	} else {
		close(s.mirrorDone)
	}
	st, err := r.VisibleState()
	if err != nil {
		s.Stop(0)
		return nil, err
	}
	s.hash = st.Hash()
	s.history = []Snapshot{{Rev: 0, State: st, RowRevs: make([]uint64, len(st.Lines))}}
	go s.writer()
	go s.loop()
	if o.Input != nil {
		go s.forward(o.Input)
	}
	go func() {
		<-ctx.Done()
		s.Stop(0)
	}()
	return s, nil
}

// Elapsed is the time since the session started, the clock of its recording.
func (s *Session) Elapsed() time.Duration { return time.Since(s.start) }

// Interactive reports whether a person drives the session.
func (s *Session) Interactive() bool { return s.output != nil }

// Rev is the current revision: it counts visible changes.
func (s *Session) Rev() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rev
}

// Done is closed once the program has exited and its output has been processed.
func (s *Session) Done() <-chan struct{} { return s.done }

// View runs fn with exclusive access to the screen, serialized with output.
func (s *Session) View(fn func(r *render.Renderer, rev uint64) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSessionEnded
	}
	return fn(s.r, s.rev)
}

// Encode builds input bytes with the screen locked (key and mouse encodings
// depend on modes the program set), then sends them.
func (s *Session) Encode(fn func(r *render.Renderer) ([]byte, error)) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSessionEnded
	}
	b, err := fn(s.r)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.Send(b)
}

// Send queues bytes for the program, in order, and records them as input.
func (s *Session) Send(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	select {
	case <-s.done:
		return ErrProgramExited
	default:
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSessionEnded
	}
	err := s.cast.Input(s.Elapsed(), b)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case s.writes <- append([]byte(nil), b...):
		return nil
	case <-s.done:
		return ErrProgramExited
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

// Mark records a labelled marker in the cast.
func (s *Session) Mark(label string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSessionEnded
	}
	return s.cast.Marker(s.Elapsed(), label)
}

// Subscribe returns a channel of events and a function that ends the
// subscription. A subscriber that falls subscriberBuffer events behind is
// dropped: its channel is closed. The channel is also closed when the session ends.
func (s *Session) Subscribe() (<-chan SessionEvent, func()) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	ch := make(chan SessionEvent, subscriberBuffer)
	id := s.nextSub
	s.nextSub++
	if s.subs == nil { // the session has ended
		close(ch)
		return ch, func() {}
	}
	s.subs[id] = ch
	return ch, func() {
		s.subMu.Lock()
		defer s.subMu.Unlock()
		if c, ok := s.subs[id]; ok {
			delete(s.subs, id)
			close(c)
		}
	}
}

func (s *Session) publish(e SessionEvent) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for id, ch := range s.subs {
		select {
		case ch <- e:
		default:
			delete(s.subs, id)
			close(ch)
		}
	}
}

func (s *Session) closeSubscribers() {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for _, ch := range s.subs {
		close(ch)
	}
	s.subs = nil
}

func (s *Session) writer() {
	for {
		select {
		case b := <-s.writes:
			if _, err := s.prog.ptmx.Write(b); err != nil {
				return
			}
		case <-s.ctx.Done():
			return
		}
	}
}

func (s *Session) forward(in io.Reader) {
	buf := make([]byte, 4096)
	for {
		n, err := in.Read(buf)
		if n > 0 {
			if s.Send(buf[:n]) != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// forwardOutput writes to the person's terminal, apart from the loop and
// without the session's lock: a terminal paused with Ctrl-S must not stop
// clients from reading the screen, or Stop. The queue is bounded, so a slow
// terminal still slows the program down.
func (s *Session) forwardOutput() {
	defer close(s.mirrorDone)
	for b := range s.mirror {
		_, _ = s.output.Write(b)
	}
	_, _ = s.output.Write(s.mirrorRest)
}

// mirrorOutput queues output for the person's terminal, waiting for room. Once
// the program has exited there is nothing left to slow down, so what is still
// to come is set aside: a slow terminal must not hide the exit or cut the
// output short.
func (s *Session) mirrorOutput(b []byte) {
	if len(s.mirrorRest) == 0 {
		select {
		case s.mirror <- b:
			return
		case <-s.ctx.Done():
			return
		case <-s.prog.exit:
		}
	}
	s.mirrorRest = append(s.mirrorRest, b...)
}

// WaitShown waits until the person's terminal, if there is one, has all of
// the program's output. It gives up when the session is stopped or ctx ends.
func (s *Session) WaitShown(ctx context.Context) {
	select {
	case <-s.mirrorDone:
	case <-s.ctx.Done():
	case <-ctx.Done():
	}
}

// After the program has exited, output still in the PTY is processed until
// none arrives for exitQuiet, or for exitDrain at most.
const (
	exitQuiet = 100 * time.Millisecond
	exitDrain = time.Second
)

// eachBatch calls process with the output from chunks, in batches, until
// chunks closes or the program exits and its last output is in. The PTY alone
// does not tell: on Linux a background job the program left keeps it open.
// It reports whether chunks closed.
func eachBatch(chunks <-chan []byte, exit <-chan struct{}, process func([][]byte)) (closed bool) {
	var quiet *time.Timer
	var quietC, drained <-chan time.Time
	for {
		var first []byte
		var ok bool
		select {
		case first, ok = <-chunks:
			if !ok {
				return true
			}
		case <-exit:
			exit = nil
			quiet = time.NewTimer(exitQuiet)
			defer quiet.Stop()
			quietC, drained = quiet.C, time.After(exitDrain)
			continue
		case <-quietC:
			return false
		case <-drained:
			return false
		}
		batch := [][]byte{first}
	more:
		for len(batch) < 64 {
			select {
			case c, ok := <-chunks:
				if !ok {
					break more
				}
				batch = append(batch, c)
			default:
				break more
			}
		}
		process(batch)
		if quiet != nil {
			quiet.Reset(exitQuiet)
		}
	}
}

// loop reads the PTY. Output that is already waiting is processed as one
// batch, and the visible state is hashed once per batch, so a program writing
// as fast as it can does not make the loop fall behind.
func (s *Session) loop() {
	defer close(s.loopDone)
	chunks := make(chan []byte, 64)
	go func() {
		defer close(chunks)
		buf := make([]byte, 32*1024)
		for {
			n, err := s.prog.ptmx.Read(buf)
			if n > 0 {
				select {
				case chunks <- append([]byte(nil), buf[:n]...):
				case <-s.ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	s.ptyHeld = !eachBatch(chunks, s.prog.exit, s.process)
	if s.mirror != nil {
		close(s.mirror)
	}
	// What a background job writes from here on is read, so that it does not
	// block, and dropped: the session's screen is as the program left it.
	go func() {
		for range chunks {
		}
	}()
	<-s.prog.exit
	// A program that has exited is no longer working or blocked.
	s.mu.Lock()
	changed := false
	if !s.closed {
		s.r.ProgramExited()
		changed = s.captureLocked()
	}
	rev := s.rev
	s.mu.Unlock()
	if changed {
		s.publish(SessionEvent{Kind: "rev", Rev: rev, At: s.Elapsed()})
	}
	s.publish(SessionEvent{Kind: "exit", Rev: s.Rev(), At: s.Elapsed(), ExitErr: s.prog.exitErr})
	close(s.done)
}

// captureLocked makes a new revision, with its snapshot, if anything visible
// changed. s.mu must be held.
func (s *Session) captureLocked() bool {
	st, err := s.r.VisibleState()
	if err != nil {
		return false
	}
	h := st.Hash()
	if h == s.hash {
		return false
	}
	s.hash = h
	s.rev++
	last := s.history[len(s.history)-1]
	above, err := s.r.ScrollbackLen()
	scrolled := above - s.above
	if err != nil || last.State.AltScreen || st.AltScreen || last.State.Cols != st.Cols {
		scrolled = 0 // another screen, or history wrapped anew: not a count of rows that left this one
	}
	s.above = above
	s.history = append(s.history, Snapshot{Rev: s.rev, At: s.Elapsed(), State: st,
		RowRevs:    rowRevs(last.State.Lines, last.RowRevs, st.Lines, scrolled, s.rev),
		StatusRevs: statusRevs(last.State.Statuses, last.StatusRevs, st.Statuses, s.rev)})
	if len(s.history) > historySize {
		s.history = slices.Delete(s.history, 0, len(s.history)-historySize)
	}
	return true
}

func (s *Session) process(batch [][]byte) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	var replies, mirrored []byte
	for _, b := range batch {
		if err := s.r.Write(b); err != nil {
			continue
		}
		replies = append(replies, s.r.TakeReplies()...)
		_ = s.cast.Output(s.Elapsed(), b)
		if s.mirror != nil {
			mirrored = append(mirrored, b...)
		}
	}
	changed := s.captureLocked()
	rev := s.rev
	s.mu.Unlock()
	if len(mirrored) > 0 {
		s.mirrorOutput(mirrored)
	}
	if len(replies) > 0 {
		select {
		case s.writes <- replies:
		case <-s.ctx.Done():
		}
	}
	if changed {
		s.publish(SessionEvent{Kind: "rev", Rev: rev, At: s.Elapsed()})
	}
}

// Resize changes the terminal to cols×rows, as resizing its window would:
// the screen reflows, the recording notes the new size, a revision is made
// for it, and the program gets SIGWINCH.
func (s *Session) Resize(cols, rows int) error {
	select {
	case <-s.done:
		return ErrProgramExited
	default:
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSessionEnded
	}
	if err := s.r.Resize(cols, rows); err != nil {
		s.mu.Unlock()
		return err
	}
	_ = s.cast.Resize(s.Elapsed(), cols, rows)
	changed := s.captureLocked()
	rev, w, h := s.rev, s.r.Width, s.r.Height
	s.mu.Unlock()
	// The renderer is resized first, so the program's redraw for the new size
	// lands on a grid of that size.
	err := pty.Setsize(s.prog.ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows), X: uint16(w), Y: uint16(h)})
	if changed {
		s.publish(SessionEvent{Kind: "rev", Rev: rev, At: s.Elapsed()})
	}
	return err
}

// signalGrace is how long Stop waits for the program to act on a signal
// before hanging it up.
const signalGrace = 2 * time.Second

// Stop ends the session: optionally signals the program's session first, then
// hangs it up as a closing terminal would, finishes the recording and returns
// the program's exit error. It is safe to call more than once.
func (s *Session) Stop(sig syscall.Signal) error {
	s.stopOnce.Do(func() {
		select {
		case <-s.done:
			if s.ptyHeld {
				s.prog.hangup() // closing the terminal ends the jobs left on it
			}
		default:
			s.endedByStop = true
			if sig != 0 {
				// The program leads its session: signal it as well as the rest,
				// and give it a moment to act on the signal before hanging up.
				pid := s.prog.cmd.Process.Pid
				_ = syscall.Kill(pid, sig)
				endSession(pid, sig)
				select {
				case <-s.prog.exit:
				case <-time.After(signalGrace):
				}
			}
			s.prog.hangup()
		}
		select {
		case <-s.loopDone:
		case <-time.After(2 * time.Second):
		}
		s.cancel()
		select { // the person's terminal gets the last output, unless it is stalled
		case <-s.mirrorDone:
		case <-time.After(time.Second):
		}
		s.closeSubscribers()
		s.mu.Lock()
		castErr := s.cast.End(s.Elapsed())
		s.closed = true
		s.r.Close()
		s.mu.Unlock()
		closeErr := s.castFile.Close()
		s.cleanupEnv()
		select {
		case <-s.prog.exit:
		case <-time.After(time.Second):
		}
		s.finishErr = errors.Join(castErr, closeErr)
		s.stopErr = errors.Join(s.prog.exitErr, castErr, closeErr)
		if s.stopErr != nil && s.prog.exitErr == nil {
			s.stopErr = fmt.Errorf("finishing the recording: %w", s.stopErr)
		}
	})
	return s.stopErr
}

// EndedByStop reports whether the program was still running when Stop was
// called, so Stop's signal (or hang-up) is what ended it.
func (s *Session) EndedByStop() bool { return s.endedByStop }

// FinishErr is Stop's error without the program's exit: a failure to finish
// the recording.
func (s *Session) FinishErr() error { return s.finishErr }

// ExitErr is the program's exit error (nil for status 0). It is meaningful
// once Done is closed.
func (s *Session) ExitErr() error {
	select {
	case <-s.prog.exit:
		return s.prog.exitErr
	default:
		return nil
	}
}
