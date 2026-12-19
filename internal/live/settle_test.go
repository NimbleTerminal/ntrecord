package live

import (
	"testing"
	"time"
)

// spinner redraws every 20ms, so the screen never settles and each input op
// waits as long as its settle limit allows.
const spinner = `i=0; while :; do i=$((i+1)); printf '\r%d ' $i; sleep 0.02; done`

func elapsed(f func()) time.Duration {
	start := time.Now()
	f()
	return time.Since(start)
}

func TestSettleLimitPerRequest(t *testing.T) {
	h := startServer(t, spinner, false)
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
	h := startServerWith(t, spinner, false, ServerOptions{Settle: &zero})
	if d := elapsed(func() { h.dial().ok("key", map[string]any{"keys": []string{"x"}}) }); d > 200*time.Millisecond {
		t.Errorf("a server default of 0 still waited %v", d)
	}
}
