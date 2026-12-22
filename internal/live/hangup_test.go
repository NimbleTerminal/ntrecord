package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	wire "nimbleterminal.dev/ntrecord/live"
)

// A one-shot client (printf … | nc -U) shuts its sending side as soon as it
// has sent its requests, and still reads the answers.
func TestHalfClosedClientGetsItsAnswers(t *testing.T) {
	h := startServer(t, `sleep 0.7; printf later; sleep 30`, false)
	for i := range 20 {
		c := h.dial()
		fmt.Fprintf(c.conn, "{\"id\":1,\"op\":\"hello\"}\n{\"id\":2,\"op\":\"wait\",\"text\":\"later\",\"timeout\":\"10s\"}\n")
		if err := c.conn.(*net.UnixConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
		c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		for id := 1; id <= 2; id++ {
			line, err := c.rd.ReadBytes('\n')
			if err != nil {
				t.Fatalf("client %d, answer %d: %v", i, id, err)
			}
			var r struct {
				ID int
				OK bool
			}
			if json.Unmarshal(line, &r) != nil || r.ID != id || !r.OK {
				t.Fatalf("client %d, answer %d = %s", i, id, line)
			}
		}
		if _, err := c.rd.ReadBytes('\n'); err == nil {
			t.Fatal("the connection stayed open after the last answer")
		}
	}
}

// A half-closed client that then really leaves is noticed.
func TestHalfClosedClientThatLeavesIsAbandoned(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := h.dial()
	fmt.Fprintf(c.conn, "{\"op\":\"type\",\"text\":%q,\"interval\":\"50ms\"}\n", strings.Repeat("a", 100))
	c.conn.(*net.UnixConn).CloseWrite()
	time.Sleep(300 * time.Millisecond)
	c.conn.Close()
	assertTypingStops(t, h)
}

func assertTypingStops(t *testing.T, h *harness) {
	t.Helper()
	time.Sleep(300 * time.Millisecond) // let the server notice
	count := func() int { return strings.Count(strings.Join(h.s.Latest().State.Lines, ""), "a") }
	n := count()
	if n == 0 {
		t.Fatal("nothing was typed at all")
	}
	time.Sleep(500 * time.Millisecond)
	if now := count(); now != n {
		t.Fatalf("typing went on after the client left: %d, then %d", n, now)
	}
}

// Input spread out by an interval stops when its client goes away, so it
// does not mix with the next client's.
func TestAbandonedInputStops(t *testing.T) {
	for name, req := range map[string]string{
		"type": fmt.Sprintf(`{"op":"type","text":%q,"interval":"50ms"}`, strings.Repeat("a", 100)),
		"key":  `{"op":"key","keys":["a"],"repeat":100,"interval":"50ms"}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := startServer(t, `cat`, false)
			c := h.dial()
			fmt.Fprintln(c.conn, req)
			time.Sleep(300 * time.Millisecond)
			c.conn.Close()
			assertTypingStops(t, h)
		})
	}
}

func TestClientCloseInterruptsACall(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := dialClient(t, h)
	got := make(chan error, 1)
	go func() {
		_, err := c.Wait(context.Background(), wire.WaitArgs{Text: "never", Timeout: wire.Duration(4 * time.Second)})
		got <- err
	}()
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	c.Close()
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Close took %v", d)
	}
	select {
	case err := <-got:
		if !errors.Is(err, wire.ErrClosed) {
			t.Fatalf("the interrupted call returned %v, want ErrClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the interrupted call never returned")
	}
	if _, err := c.Hello(context.Background()); !errors.Is(err, wire.ErrClosed) {
		t.Fatalf("call after Close = %v", err)
	}
}

func TestQueuedClientCallHonorsItsContext(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := dialClient(t, h)
	first := make(chan error, 1)
	go func() {
		_, err := c.Wait(context.Background(), wire.WaitArgs{Text: "ready", Timeout: wire.Duration(10 * time.Second)})
		first <- err
	}()
	time.Sleep(200 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.Hello(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued call = %v, want its deadline", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("a 200ms deadline took %v", d)
	}
	h.s.Send([]byte("ready\r"))
	if err := <-first; err != nil {
		t.Fatalf("the call in flight was disturbed: %v", err)
	}
	if _, err := c.Hello(context.Background()); err != nil {
		t.Fatalf("the client is unusable afterwards: %v", err)
	}
}
