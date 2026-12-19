package live

import "testing"

func TestScrollbackOp(t *testing.T) {
	h := startServer(t, `i=0; while [ $i -lt 30 ]; do echo line$i; i=$((i+1)); done; echo end; sleep 30`, false) // 40x8
	c := h.dial()
	c.ok("wait", map[string]any{"text": "end", "timeout": "5s"})
	all := c.ok("scrollback", map[string]any{"from": 0, "count": 1000})
	total := int(all["total"].(float64))
	got := all["lines"].([]any)
	if total < 20 || len(got) != total || got[0] != "line0" {
		t.Fatalf("scrollback from 0: total %d, %v", total, got)
	}
	last := c.ok("scrollback", map[string]any{"count": 3}) // the 3 rows nearest the screen
	if l := last["lines"].([]any); len(l) != 3 || l[2] != got[total-1] || last["from"] != float64(total-3) {
		t.Fatalf("last 3 rows: %v", last)
	}
	if r := c.ok("scrollback", map[string]any{"count": 2, "cells": true}); r["runs"] == nil {
		t.Fatalf("cells: %v", r)
	}
	for _, bad := range []map[string]any{{"from": -1}, {"count": -1}, {"count": 20000}} {
		if r := c.call("scrollback", bad); r.OK || r.Error.Code != CodeBadRequest {
			t.Errorf("scrollback %v: %+v", bad, r)
		}
	}
}
