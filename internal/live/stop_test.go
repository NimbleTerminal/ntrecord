package live

import (
	"context"
	"testing"
	"time"

	wire "nimbleterminal.dev/ntrecord/live"
)

// Stopping a program that is still running ends it with ntrecord's own
// signal: that is what was asked for, so the result says so and is no error.
func TestStopEndsRunningProgramWithoutError(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := dialClient(t, h)
	res, err := c.Stop(context.Background(), wire.StopArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stopped || res.Signal != "HUP" || res.Error != "" || res.Exit == nil {
		t.Fatalf("Stop = %+v, want stopped by HUP with no error", res)
	}
}

func TestStopWithSignalNamesIt(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := dialClient(t, h)
	res, err := c.Stop(context.Background(), wire.StopArgs{Signal: "term"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stopped || res.Signal != "TERM" || res.Error != "" {
		t.Fatalf("Stop = %+v, want stopped by TERM with no error", res)
	}
}

// A program that already exited was not stopped: the result is its own exit.
func TestStopAfterExitReportsTheProgramsExit(t *testing.T) {
	h := startServer(t, `exit 3`, false)
	c := dialClient(t, h)
	ctx := context.Background()
	if _, err := c.Wait(ctx, wire.WaitArgs{Exit: true, Timeout: wire.Duration(5 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	res, err := c.Stop(ctx, wire.StopArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stopped || res.Signal != "" || res.Exit == nil || *res.Exit != 3 {
		t.Fatalf("Stop = %+v, want the program's own exit 3", res)
	}
}
