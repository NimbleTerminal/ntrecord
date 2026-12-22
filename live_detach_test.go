package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var (
	builtOnce sync.Once
	builtBin  string
	builtErr  error
)

// detachBinary builds ntrecord once: a detached session re-runs the binary,
// and in a test os.Executable is the test binary.
func detachBinary(t *testing.T) {
	t.Helper()
	builtOnce.Do(func() {
		dir, err := os.MkdirTemp("", "ntrecord-bin-")
		if err != nil {
			builtErr = err
			return
		}
		builtBin = filepath.Join(dir, "ntrecord")
		if out, err := exec.Command("go", "build", "-o", builtBin, ".").CombinedOutput(); err != nil {
			builtErr = err
			builtBin = string(out)
		}
	})
	if builtErr != nil {
		t.Fatalf("building ntrecord: %v\n%s", builtErr, builtBin)
	}
	prev := selfExecutable
	selfExecutable = func() (string, error) { return builtBin, nil }
	t.Cleanup(func() { selfExecutable = prev })
}

type detachInfo struct {
	Socket  string `json:"socket"`
	PID     int    `json:"pid"`
	Dir     string `json:"dir"`
	Session string `json:"session"`
	Log     string `json:"log"`
}

// One command starts the session in the background and returns once it can
// be driven, saying where it is.
func TestLiveDetachReturnsOnceReady(t *testing.T) {
	detachBinary(t)
	sd := shortDir(t)
	dir := filepath.Join(t.TempDir(), "sess")
	sock := filepath.Join(sd, "s.sock")
	var out, errb bytes.Buffer
	start := time.Now()
	err := run([]string{"live", "--detach", "--dir", dir, "--socket", sock, "--cols", "40", "--rows", "8", "--",
		"/bin/sh", "-c", "printf 'ready\\n'; sleep 30"}, &out, &errb)
	if err != nil {
		t.Fatalf("live --detach: %v\n%s", err, errb.String())
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("live --detach took %v", time.Since(start))
	}
	var info detachInfo
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &info); err != nil {
		t.Fatalf("output is not one JSON object: %q", out.String())
	}
	if info.Socket != sock || info.Dir != dir || info.PID <= 0 || info.Session == "" || info.Log == "" {
		t.Fatalf("info = %+v", info)
	}
	ctlS := func(args ...string) string {
		t.Helper()
		var o bytes.Buffer
		if err := run(append([]string{"ctl", "--socket", sock}, args...), &o, &bytes.Buffer{}); err != nil {
			t.Fatalf("ctl %v: %v", args, err)
		}
		return o.String()
	}
	ctlS("wait", "--text", "ready", "--timeout", "5s")
	if s := ctlS("stop"); !strings.Contains(s, `"stopped":true`) {
		t.Fatalf("stop = %s", s)
	}
	waitGone(t, info.PID)
}

// With --info, the file is written as usual.
func TestLiveDetachWritesInfoFile(t *testing.T) {
	detachBinary(t)
	sd := shortDir(t)
	infoPath := filepath.Join(sd, "i.json")
	var out bytes.Buffer
	if err := run([]string{"live", "--detach", "--info", infoPath, "--dir", filepath.Join(t.TempDir(), "s"), "--socket", filepath.Join(sd, "s.sock"),
		"--", "/bin/sh", "-c", "sleep 30"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(infoPath); err != nil {
		t.Fatalf("no info file: %v", err)
	}
	var info detachInfo
	json.Unmarshal(bytes.TrimSpace(out.Bytes()), &info)
	if err := run([]string{"ctl", "--info", infoPath, "stop"}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	waitGone(t, info.PID)
}

// waitGone waits for a detached live to finish writing its session and exit.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for pid > 0 && syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("detached live %d still running after stop", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A session that can't start says why, instead of returning success.
func TestLiveDetachReportsAFailedStart(t *testing.T) {
	detachBinary(t)
	sd := shortDir(t)
	os.Chmod(sd, 0o777) // a socket directory others can write to is refused
	defer os.Chmod(sd, 0o700)
	err := run([]string{"live", "--detach", "--dir", filepath.Join(t.TempDir(), "s"), "--socket", filepath.Join(sd, "s.sock"),
		"--", "/bin/sh", "-c", "sleep 30"}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "writable by others") {
		t.Fatalf("err = %v", err)
	}
}

func TestLiveDetachRefusesInteractive(t *testing.T) {
	err := run([]string{"live", "--detach", "--interactive", "--", "/bin/sh"}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--detach") {
		t.Fatalf("err = %v", err)
	}
}
