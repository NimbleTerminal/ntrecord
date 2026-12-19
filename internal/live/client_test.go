package live

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	wire "nimbleterminal.dev/ntrecord/live"
)

func dialClient(t *testing.T, h *harness) *wire.Client {
	t.Helper()
	c, err := wire.Dial(context.Background(), h.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestClientDrivesSession(t *testing.T) {
	h := startServer(t, `cat`, false)
	ctx := context.Background()
	c := dialClient(t, h)
	hi, err := c.Hello(ctx)
	if err != nil || hi.Protocol != wire.Protocol || hi.Cols != 40 {
		t.Fatalf("Hello = %+v, %v", hi, err)
	}
	if _, err := c.Type(ctx, wire.TypeArgs{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	w, err := c.Wait(ctx, wire.WaitArgs{Text: "hel+o", Timeout: wire.Duration(5 * time.Second)})
	if err != nil || w.Matched != "hello" {
		t.Fatalf("Wait = %+v, %v", w, err)
	}
	scr, err := c.Screen(ctx, wire.ScreenArgs{Cells: true})
	if err != nil || scr.Lines[0] != "hello" || len(scr.Runs) == 0 || scr.Rev != w.Rev {
		t.Fatalf("Screen = %+v, %v", scr, err)
	}
	if _, err := c.Key(ctx, wire.KeyArgs{Keys: []string{"Enter"}}); err != nil {
		t.Fatal(err)
	}
	if d, err := c.Diff(ctx, wire.DiffArgs{Since: scr.Rev}); err != nil || len(d.Changed) == 0 {
		t.Fatalf("Diff = %+v, %v", d, err)
	}
	if imgs, err := c.Images(ctx); err != nil || imgs == nil || len(imgs) != 0 {
		t.Fatalf("Images = %#v, %v", imgs, err)
	}
	if st, err := c.Status(ctx); err != nil || st == nil {
		t.Fatalf("Status = %#v, %v", st, err)
	}
	if _, err := c.Mark(ctx, wire.MarkArgs{Note: "step 1"}); err != nil {
		t.Fatal(err)
	}
	if sb, err := c.Scrollback(ctx, wire.ScrollbackArgs{}); err != nil || sb.Lines == nil {
		t.Fatalf("Scrollback = %+v, %v", sb, err)
	}
	if _, err := c.Resize(ctx, wire.ResizeArgs{Cols: 30, Rows: 6}); err != nil {
		t.Fatal(err)
	}
	if hi, _ := c.Hello(ctx); hi.Cols != 30 {
		t.Fatalf("after Resize: %+v", hi)
	}
	kf, err := c.Keyframe(ctx)
	if _, serr := os.Stat(kf.Path); err != nil || serr != nil {
		t.Fatalf("Keyframe = %+v, %v", kf, err)
	}
	// A relative path is relative to the client, not the server.
	t.Chdir(t.TempDir())
	shot, err := c.Shot(ctx, wire.ShotArgs{Path: "s.png"})
	if wd, _ := os.Getwd(); err != nil || shot.Path != filepath.Join(wd, "s.png") {
		t.Fatalf("Shot = %+v, %v", shot, err)
	}
	if _, err := os.Stat("s.png"); err != nil {
		t.Fatal(err)
	}
	stop, err := c.Stop(ctx, wire.StopArgs{})
	if err != nil || stop.Exit == nil {
		t.Fatalf("Stop = %+v, %v", stop, err)
	}
}

func TestClientErrors(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := dialClient(t, h)
	_, err := c.Key(context.Background(), wire.KeyArgs{Keys: []string{"NoSuchKey"}})
	var e *wire.Error
	if !errors.As(err, &e) || e.Code != wire.CodeUnknownKey || wire.ErrorCode(err) != wire.CodeUnknownKey {
		t.Fatalf("unknown key: %v", err)
	}
	if _, err := c.Hello(context.Background()); err != nil {
		t.Fatalf("a refused request leaves the client usable: %v", err)
	}
}

// A call cut short by its context abandons the request; the next call
// reconnects.
func TestClientContextCancelReconnects(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := dialClient(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Wait(ctx, wire.WaitArgs{Text: "NEVER", Timeout: wire.Duration(30 * time.Second)})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Fatalf("Wait under a 200ms context: %v after %v", err, time.Since(start))
	}
	if hi, err := c.Hello(context.Background()); err != nil || hi.Protocol == "" {
		t.Fatalf("after a cancelled call: %+v, %v", hi, err)
	}
}

func TestClientConcurrentCalls(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := dialClient(t, h)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.Screen(context.Background(), wire.ScreenArgs{})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestClientEvents(t *testing.T) {
	h := startServer(t, `cat`, false)
	ctx := context.Background()
	c := dialClient(t, h)
	ev, err := c.Events(ctx, wire.EventsArgs{Frames: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ev.Close()
	first, err := ev.Next()
	if err != nil || first.Event != "rev" || first.Lines == nil {
		t.Fatalf("first event %+v, %v", first, err)
	}
	c.Type(ctx, wire.TypeArgs{Text: "abc"})
	for {
		e, err := ev.Next()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(e.Lines, "\n"), "abc") {
			break
		}
	}
	since := uint64(1000)
	if _, err := c.Events(ctx, wire.EventsArgs{Since: &since}); wire.ErrorCode(err) != wire.CodeBadRequest {
		t.Fatalf("events since a future rev: %v", err)
	}
}

func TestClientEventsEndAfterExit(t *testing.T) {
	h := startServer(t, `exit 4`, false)
	c := dialClient(t, h)
	ev, err := c.Events(context.Background(), wire.EventsArgs{})
	if err != nil {
		t.Fatal(err)
	}
	defer ev.Close()
	var last wire.Event
	for {
		e, err := ev.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		last = e
	}
	if last.Event != "exit" || last.Exit == nil || *last.Exit != 4 {
		b, _ := json.Marshal(last)
		t.Fatalf("last event %s", b)
	}
}

func TestDialInfoWaitsForTheFile(t *testing.T) {
	h := startServer(t, `cat`, false)
	info := filepath.Join(t.TempDir(), "info.json")
	go func() {
		time.Sleep(300 * time.Millisecond)
		b, _ := json.Marshal(wire.Info{Socket: h.socket, Session: "test"})
		os.WriteFile(info, b, 0o600)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := wire.DialInfo(ctx, info)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Hello(ctx); err != nil {
		t.Fatal(err)
	}
	short, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	if _, err := wire.DialInfo(short, filepath.Join(t.TempDir(), "never.json")); err == nil {
		t.Fatal("DialInfo of a file that never appears succeeded")
	}
}
