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
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/term"

	"nimbleterminal.dev/ntrecord/internal/live"
	"nimbleterminal.dev/ntrecord/internal/record"
	"nimbleterminal.dev/ntrecord/internal/tape"
)

const liveUsage = `Usage: ntrecord live [flags] -- <program> [args...]

Runs a program on a PTY with a local control socket. Drive and observe it with
ntrecord ctl. Everything is recorded in the session directory: session.cast
(output, input, markers), control.jsonl (every request) and keyframes/.

Flags:
  --socket PATH        control socket (default: a private directory)
  --info PATH          write {"socket","pid","dir","session"} as JSON once ready
  --dir DIR            session directory (default ./ntrecord-live-<session>)
  --cols N --rows N    terminal size (default 120x36)
  --theme NAME         theme, as for tapes
  --font-size N        font size in pixels
  --keyframe-every D   periodic keyframes (default 10s; 0 turns them off)
  --interactive        attach this terminal: a person drives, socket clients observe;
                       ends when the program exits
  --exit-with-program  stop serving when the program exits`

type sessionInfo struct {
	Socket  string `json:"socket"`
	PID     int    `json:"pid"`
	Dir     string `json:"dir"`
	Session string `json:"session"`
}

type sessionFile struct {
	Session string     `json:"session"`
	Program []string   `json:"program"`
	Cols    int        `json:"cols"`
	Rows    int        `json:"rows"`
	Theme   string     `json:"theme,omitempty"`
	Start   time.Time  `json:"start"`
	End     *time.Time `json:"end,omitempty"`
	Exit    *int       `json:"exit,omitempty"`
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
	interactive := fs.Bool("interactive", false, "")
	exitWithProgram := fs.Bool("exit-with-program", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	command := fs.Args()
	if len(command) == 0 {
		return errors.New("live: give a program to run after -- (see ntrecord live --help)")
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
	o := record.SessionOptions{Config: cfg, Command: command, Dir: dir}
	notes := stdout
	if *interactive {
		notes = stderr
		o.Input, o.Output = os.Stdin, stdout
		if term.IsTerminal(int(os.Stdin.Fd())) {
			if w, h, err := term.GetSize(int(os.Stdin.Fd())); err == nil && (w < *cols || h < *rows) {
				fmt.Fprintf(stderr, "ntrecord live: your terminal is %dx%d, smaller than the session's %dx%d\n", w, h, *cols, *rows)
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
	sf := sessionFile{Session: id, Program: command, Cols: *cols, Rows: *rows, Theme: *theme, Start: started, Version: version}
	if err := writeJSONAtomic(filepath.Join(dir, "session.json"), sf); err != nil {
		s.Stop(0)
		return err
	}
	// A person driving from this terminal is done when their program is:
	// otherwise they'd be left in a raw terminal with nothing to type into.
	sv, err := live.Listen(socket, s, dir, live.ServerOptions{KeyframeEvery: *keyframeEvery, ExitWithProgram: *exitWithProgram || *interactive, SessionID: id, Program: command})
	if err != nil {
		s.Stop(0)
		return err
	}
	if *infoFlag != "" {
		if err := writeJSONAtomic(*infoFlag, sessionInfo{Socket: socket, PID: os.Getpid(), Dir: dir, Session: id}); err != nil {
			sv.Close()
			s.Stop(0)
			return err
		}
	}
	fmt.Fprintf(notes, "socket: %s\ndir: %s\n", socket, dir)
	serveErr := sv.Serve(ctx)
	stopErr := s.Stop(0)
	end := time.Now()
	code := -1
	var ec interface{ ExitCode() int }
	if exitErr := s.ExitErr(); exitErr == nil {
		code = 0
	} else if errors.As(exitErr, &ec) {
		code = ec.ExitCode()
	}
	sf.End, sf.Exit = &end, &code
	writeJSONAtomic(filepath.Join(dir, "session.json"), sf)
	if *infoFlag != "" {
		os.Remove(*infoFlag)
	}
	// The exit status is the session's record, not this command's failure: a
	// stopped session ends its program with a hangup.
	fmt.Fprintf(notes, "exit: %d\n", code)
	_ = stopErr
	return serveErr
}
