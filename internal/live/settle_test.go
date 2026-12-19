package live

import (
	"fmt"
	"testing"
	"time"
)

// startBusyServer serves a session whose screen changes every few milliseconds,
// so it never settles and each input op waits as long as its settle limit
// allows. The changes are input the terminal echoes, sent from here: a script
// that starts a sleep for each redraw leaves gaps on a slow machine that are
// long enough to count as settled.
func startBusyServer(t *testing.T, opt ServerOptions) *harness {
	t.Helper()
	h := startServerWith(t, `cat`, false, opt)
	stop, stopped := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(stop); <-stopped })
	go func() {
		defer close(stopped)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-tick.C:
				h.s.Send(fmt.Appendf(nil, "%d\r", i))
			}
		}
	}()
	return h
}

func elapsed(f func()) time.Duration {
	start := time.Now()
	f()
	return time.Since(start)
}

func TestSettleLimitPerRequest(t *testing.T) {
	h := startBusyServer(t, ServerOptions{})
	c := h.dial()
	if d := elapsed(func() { c.ok("key", map[string]any{"keys": []string{"x"}, "settle": "0s"}) }); d > 200*time.Millisecond {
		t.Errorf("settle 0s took %v", d)
	}
	if d := elapsed(func() { c.ok("type", map[string]any{"text": "y", "settle": "250ms"}) }); d < 200*time.Millisecond || d > 700*time.Millisecond {
		t.Errorf("settle 250ms took %v", d)
	}
	for _, op := range []struct {
		name string
		args map[string]any
	}{
		{"paste", map[string]any{"text": "p", "settle": "0s"}},
		{"resize", map[string]any{"cols": 30, "rows": 6, "settle": "0s"}},
	} {
		if d := elapsed(func() { c.ok(op.name, op.args) }); d > 200*time.Millisecond {
			t.Errorf("%s with settle 0s took %v", op.name, d)
		}
	}
	if d := elapsed(func() { c.ok("key", map[string]any{"keys": []string{"z"}}) }); d < 900*time.Millisecond {
		t.Errorf("the default settle (1s on a busy screen) took %v", d)
	}
}

func TestSettleServerDefault(t *testing.T) {
	zero := time.Duration(0)
	h := startBusyServer(t, ServerOptions{Settle: &zero})
	if d := elapsed(func() { h.dial().ok("key", map[string]any{"keys": []string{"x"}}) }); d > 200*time.Millisecond {
		t.Errorf("a server default of 0 still waited %v", d)
	}
}
