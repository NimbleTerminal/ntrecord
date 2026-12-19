package record

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/creack/pty"

	"nimbleterminal.dev/ntrecord/internal/tape"
	"nimbleterminal.dev/ntrecord/internal/terminfo"
)

// program is a recorded program running on a PTY.
type program struct {
	cmd     *exec.Cmd
	ptmx    *os.File      // the pollable PTY master
	exit    chan struct{} // closed when the program has exited
	exitErr error         // the program's exit error; read only after exit is closed
}

// prepareEnv makes the recorded program's environment, with ntrecord's
// terminfo in a private directory (removed by cleanup), and checks Require.
// If the terminfo cannot be installed, the program gets xterm-256color.
func prepareEnv(cfg tape.Config) (env []string, cleanup func(), err error) {
	cleanup = func() {}
	terminfoDir, err := os.MkdirTemp("", "ntrecord-terminfo-")
	if err == nil {
		dir := terminfoDir
		cleanup = func() { os.RemoveAll(dir) }
		if err = terminfo.Install(terminfoDir); err != nil {
			terminfoDir = ""
		}
	} else {
		terminfoDir = ""
	}
	env = recordingEnv(cfg, terminfoDir)
	for _, name := range cfg.Require {
		if _, err := lookPath(name, env); err != nil {
			cleanup()
			return nil, func() {}, fmt.Errorf("Require %s: %w", name, err)
		}
	}
	return env, cleanup, nil
}

// startProgram starts args (or the configured shell, interactive) on a new
// PTY of the given size, as the leader of its own session.
func startProgram(cfg tape.Config, env, args []string, cols, rows, width, height int) (*program, error) {
	if len(args) == 0 {
		args = []string{cfg.Shell, "-i"}
	}
	executable, err := lookPath(args[0], env)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(executable, args[1:]...)
	cmd.Env = env
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows), X: uint16(width), Y: uint16(height)})
	if err != nil {
		return nil, fmt.Errorf("start PTY: %w", err)
	}
	master, err := pollablePTY(ptmx)
	_ = ptmx.Close()
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("prepare PTY I/O: %w", err)
	}
	p := &program{cmd: cmd, ptmx: master, exit: make(chan struct{})}
	go func() { p.exitErr = cmd.Wait(); close(p.exit) }()
	return p, nil
}

// hangup ends the program's session as a closing terminal would: close the
// PTY (SIGHUP to the foreground group), SIGHUP the whole session, background
// jobs included, give it hangupGrace, then kill what is left. The leader gets
// only the terminal's SIGHUP: a second one cuts bash's cleanup short.
func (p *program) hangup() {
	sid := p.cmd.Process.Pid
	_ = p.ptmx.Close()
	endSession(sid, syscall.SIGHUP)
	select {
	case <-p.exit:
	case <-time.After(hangupGrace):
	}
	endSession(sid, syscall.SIGKILL)
	_ = p.cmd.Process.Kill()
}
