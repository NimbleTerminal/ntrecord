package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"nimbleterminal.dev/ntrecord/internal/live"
	"nimbleterminal.dev/ntrecord/internal/record"
	"nimbleterminal.dev/ntrecord/internal/tape"
	wire "nimbleterminal.dev/ntrecord/live"
)

const liveUsage = `Usage: ntrecord live [flags] -- <program> [args...]

Runs a program on a PTY with a local control socket. Drive and observe it with
ntrecord ctl. Everything is recorded in the session directory: session.cast
(output, input, markers), control.jsonl (every request) and keyframes/.

Flags:
  --socket PATH        control socket (default: a private directory)
  --info PATH          write {"socket","pid","dir","session"} as JSON once ready
  --dir DIR            session directory (default ./ntrecord-live-<session>)
  --cols N --rows N    terminal size (default 120x36; with --interactive,
                       your terminal's size, followed as it changes)
  --theme NAME         theme, as for tapes
  --font-size N        font size in pixels
  --keyframe-every D   periodic keyframes (default 10s; 0 turns them off)
  --settle D           the longest input ops wait for the screen to settle
                       (default 1s; 0 answers at once)
  --interactive        attach this terminal: a person drives, socket clients observe;
                       ends when the program exits
  --linger D           after the program exits, keep answering (its last screen,
                       its exit) for D, then stop (default 30s); "forever" keeps
                       serving until a stop
  --exit-with-program  stop serving as soon as the program exits (--linger 0)
  --detach             run the session in the background and return once it
                       can be driven, printing {"socket","pid","dir","session",
                       "log"} as one JSON line (its output goes to log)`

type sessionFile struct {
	Session string     `json:"session"`
	Program []string   `json:"program"`
	Cols    int        `json:"cols"`
	Rows    int        `json:"rows"`
	Theme   string     `json:"theme,omitempty"`
	Start   time.Time  `json:"start"`
	End     *time.Time `json:"end,omitempty"`
	Exit    *int       `json:"exit,omitempty"`   // 128+N when signal N ended it
	Signal  string     `json:"signal,omitempty"` // that signal, such as KILL
	Version string     `json:"ntrecord"`
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// followSize resizes s to the terminal at fd each time winch fires, until
// done closes.
func followSize(done <-chan struct{}, fd int, s interface{ Resize(cols, rows int) error }, winch <-chan os.Signal) {
	for {
		select {
		case <-done:
			return
		case <-winch:
			if w, h, err := term.GetSize(fd); err == nil {
				_ = s.Resize(w, h)
			}
		}
	}
}

// prepareSocket picks or checks the socket path. A path in a directory that
// is not the user's own, or that others can write to, is refused. A leftover
// socket nobody listens on is removed; one with a listener is refused.
func prepareSocket(path, session string) (string, error) {
	if path == "" {
		base := os.Getenv("XDG_RUNTIME_DIR")
		var dir string
		if base != "" {
			dir = filepath.Join(base, "ntrecord")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return "", err
			}
		} else {
			d, err := os.MkdirTemp("", "ntrecord-live-")
			if err != nil {
				return "", err
			}
			dir = d
		}
		path = filepath.Join(dir, session+".sock")
	}
	dir := filepath.Dir(path)
	fi, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return "", fmt.Errorf("socket directory %s is not yours; use a private directory", dir)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return "", fmt.Errorf("socket directory %s is writable by others; use a private directory", dir)
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return "", fmt.Errorf("--socket %s exists and is not a socket; refusing to replace it", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return "", fmt.Errorf("socket %s is in use by another ntrecord live session", path)
		}
		if err := os.Remove(path); err != nil {
			return "", err
		}
	}
	return path, nil
}

func liveCommand(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("live", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprintln(stdout, liveUsage) }
	socketFlag := fs.String("socket", "", "")
	infoFlag := fs.String("info", "", "")
	dirFlag := fs.String("dir", "", "")
	cols := fs.Int("cols", 120, "")
	rows := fs.Int("rows", 36, "")
	theme := fs.String("theme", "", "")
	fontSize := fs.Float64("font-size", 0, "")
	keyframeEvery := fs.Duration("keyframe-every", 10*time.Second, "")
	settle := fs.Duration("settle", time.Second, "")
	interactive := fs.Bool("interactive", false, "")
	exitWithProgram := fs.Bool("exit-with-program", false, "")
	lingerFlag := fs.String("linger", "30s", "")
	detach := fs.Bool("detach", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		if name, ok := strings.CutPrefix(err.Error(), "flag provided but not defined: "); ok {
			return fmt.Errorf("live: %s is not a flag of ntrecord live: its own flags go before --, the program's go after -- (ntrecord live [flags] -- <program> %s)", name, name)
		}
		return err
	}
	exitWith, linger, err := parseLinger(*lingerFlag)
	if err != nil {
		return err
	}
	if *exitWithProgram || *interactive {
		// A person driving from this terminal is done when their program is:
		// otherwise they'd be left in a raw terminal with nothing to type into.
		exitWith, linger = true, 0
	}
	command := fs.Args()
	if len(command) == 0 {
		return errors.New("live: give a program to run after -- (see ntrecord live --help)")
	}
	if *detach {
		if *interactive {
			return errors.New("live: --detach and --interactive don't go together: a detached session has no terminal to attach")
		}
		return detachLive(args[:len(args)-len(command)], command, *infoFlag, stdout)
	}
	var b [4]byte
	rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	socket, err := prepareSocket(*socketFlag, id)
	if err != nil {
		return err
	}
	dir := *dirFlag
	if dir == "" {
		dir = "ntrecord-live-" + id
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return err
	}
	cfg := tape.DefaultConfig()
	cfg.Cols, cfg.Rows, cfg.Version = *cols, *rows, version
	if *theme != "" {
		cfg.Theme = *theme
	}
	if *fontSize > 0 {
		cfg.FontSize = *fontSize
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sizeSet := false // --cols or --rows given: a fixed size
	fs.Visit(func(f *flag.Flag) { sizeSet = sizeSet || f.Name == "cols" || f.Name == "rows" })
	followTerminal := false
	o := record.SessionOptions{Config: cfg, Command: command, Dir: dir}
	notes := stdout
	if *interactive {
		notes = stderr
		o.Input, o.Output = os.Stdin, stdout
		if term.IsTerminal(int(os.Stdin.Fd())) {
			w, h, err := term.GetSize(int(os.Stdin.Fd()))
			switch {
			case err != nil:
			case !sizeSet: // the session is your terminal, and follows it
				cfg.Cols, cfg.Rows = w, h
				o.Config = cfg
				followTerminal = true
			case w < cfg.Cols || h < cfg.Rows:
				fmt.Fprintf(stderr, "ntrecord live: your terminal is %dx%d, smaller than the session's %dx%d\n", w, h, cfg.Cols, cfg.Rows)
			}
			state, err := term.MakeRaw(int(os.Stdin.Fd()))
			if err != nil {
				return err
			}
			defer term.Restore(int(os.Stdin.Fd()), state)
		}
	}
	s, err := record.StartSession(context.Background(), o)
	if err != nil {
		return err
	}
	started := time.Now()
	if followTerminal {
		winch := make(chan os.Signal, 1)
		signal.Notify(winch, syscall.SIGWINCH)
		defer signal.Stop(winch)
		go followSize(s.Done(), int(os.Stdin.Fd()), s, winch)
	}
	sf := sessionFile{Session: id, Program: command, Cols: o.Config.Cols, Rows: o.Config.Rows, Theme: *theme, Start: started, Version: version}
	if err := writeJSONAtomic(filepath.Join(dir, "session.json"), sf); err != nil {
		s.Stop(0)
		return err
	}
	sv, err := live.Listen(socket, s, dir, live.ServerOptions{Settle: settle, KeyframeEvery: *keyframeEvery, ExitWithProgram: exitWith, Linger: linger, SessionID: id, Program: command, Version: version})
	if err != nil {
		s.Stop(0)
		return err
	}
	if *infoFlag != "" {
		if err := writeJSONAtomic(*infoFlag, wire.Info{Socket: socket, PID: os.Getpid(), Dir: dir, Session: id}); err != nil {
			sv.Close()
			s.Stop(0)
			return err
		}
	}
	// Printed apart: a stalled terminal must not keep the session from serving.
	lines, printed := make(chan string, 2), make(chan struct{})
	go func() {
		defer close(printed)
		for l := range lines {
			io.WriteString(notes, l)
		}
	}()
	lines <- fmt.Sprintf("socket: %s\ndir: %s\n", socket, dir)
	serveErr := sv.Serve(ctx)
	s.WaitShown(ctx) // a program that ended by itself; a stopped session doesn't wait for a slow terminal
	stopErr := s.Stop(0)
	end := time.Now()
	code, sig := live.ExitStatus(s.ExitErr())
	sf.End, sf.Exit, sf.Signal = &end, &code, sig
	writeJSONAtomic(filepath.Join(dir, "session.json"), sf)
	if *infoFlag != "" {
		removeInfo(*infoFlag, id)
	}
	// The exit status is the session's record, not this command's failure: a
	// stopped session ends its program with a hangup.
	lines <- fmt.Sprintf("exit: %d\n", code)
	close(lines)
	select {
	case <-printed:
	case <-time.After(time.Second): // nor may it keep the session from ending
	}
	_ = stopErr
	return serveErr
}

// removeInfo removes the info file at path if it is still this session's: a
// newer session may have been started with the same --info.
func removeInfo(path, session string) {
	if info, err := wire.ReadInfo(path); err == nil && info.Session == session {
		os.Remove(path)
	}
}

// parseLinger reads --linger: a duration (0 stops as soon as the program
// exits) or "forever" (serve until a stop, as before lingering).
func parseLinger(v string) (exitWithProgram bool, linger time.Duration, err error) {
	if v == "forever" {
		return false, 0, nil
	}
	d, err := time.ParseDuration(v)
	if v == "0" {
		d, err = 0, nil
	}
	if err != nil || d < 0 {
		return false, 0, fmt.Errorf("live: --linger takes a duration like 30s, 0 or forever, not %q", v)
	}
	return true, d, nil
}

// selfExecutable is the ntrecord binary a detached session runs (a test
// points it at a built binary: there, os.Executable is the test).
var selfExecutable = os.Executable

// detachReady is how long --detach waits for the session to be drivable.
const detachReady = 15 * time.Second

// detachLive runs `ntrecord live` again, without --detach, in its own session
// in the background, waits until it has written its info file, and prints
// that info (and where its output goes) as one JSON line. flagArgs are live's
// own arguments as given (they may end with the -- terminator).
func detachLive(flagArgs, command []string, info string, stdout io.Writer) error {
	exe, err := selfExecutable()
	if err != nil {
		return fmt.Errorf("live --detach: %w", err)
	}
	tmp, err := os.MkdirTemp("", "ntrecord-detach-")
	if err != nil {
		return err
	}
	childArgs := []string{"live"}
	for _, a := range flagArgs {
		switch {
		case a == "--":
		case a == "-detach" || a == "--detach" || strings.HasPrefix(a, "-detach=") || strings.HasPrefix(a, "--detach="):
		default:
			childArgs = append(childArgs, a)
		}
	}
	if info == "" {
		info = filepath.Join(tmp, "info.json")
		childArgs = append(childArgs, "--info", info)
	}
	childArgs = append(append(childArgs, "--"), command...)
	logPath := filepath.Join(tmp, "live.log")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, childArgs...)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	logf.Close()
	if err != nil {
		return fmt.Errorf("live --detach: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	deadline := time.After(detachReady)
	for {
		// The info file names this child's pid: an older session's file at
		// the same path is not mistaken for this one.
		var got wire.Info
		if data, err := os.ReadFile(info); err == nil && json.Unmarshal(data, &got) == nil && got.PID == cmd.Process.Pid {
			out, err := json.Marshal(struct {
				wire.Info
				Log string `json:"log"`
			}{got, logPath})
			if err != nil {
				return err
			}
			fmt.Fprintln(stdout, string(out))
			return nil // the goroutine above is in Wait: nothing to release
		}
		select {
		case werr := <-exited:
			log, _ := os.ReadFile(logPath)
			return fmt.Errorf("live --detach: the session ended before it was ready (%v): %s", werr, strings.TrimSpace(string(log)))
		case <-deadline:
			return fmt.Errorf("live --detach: the session was not ready after %v; its output is in %s", detachReady, logPath)
		case <-time.After(20 * time.Millisecond):
		}
	}
}
