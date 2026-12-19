package live

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rawCall sends one line and returns the raw response line.
func rawCall(t *testing.T, c *client, line string) map[string]json.RawMessage {
	t.Helper()
	c.conn.Write([]byte(line + "\n"))
	c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	b, err := c.rd.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	json.Unmarshal(b, &m)
	return m
}

// Request ids may be numbers or strings, and come back exactly as sent.
func TestRequestIDsEchoed(t *testing.T) {
	h := startServer(t, `cat`, false)
	c := h.dial()
	for _, id := range []string{`"step-1"`, `7`, `0`} {
		if got := rawCall(t, c, `{"id":`+id+`,"op":"hello"}`); string(got["id"]) != id || string(got["ok"]) != "true" {
			t.Errorf("id %s came back as %s (ok %s)", id, got["id"], got["ok"])
		}
	}
	if got := rawCall(t, c, `{"op":"hello"}`); got["id"] != nil || string(got["ok"]) != "true" {
		t.Errorf("a request without an id: %v", got)
	}
	for _, id := range []string{`{"x":1}`, `[1]`, `true`} {
		got := rawCall(t, c, `{"id":`+id+`,"op":"hello"}`)
		if string(got["ok"]) != "false" || !strings.Contains(string(got["error"]), CodeBadRequest) {
			t.Errorf("id %s: %v", id, got)
		}
	}
	rawCall(t, c, `{"id":"t-1","op":"type","text":"x","settle":"0s"}`)
	log, _ := os.ReadFile(filepath.Join(h.dir, "control.jsonl"))
	if !strings.Contains(string(log), `"id":"t-1"`) {
		t.Fatalf("control log lacks the string id:\n%s", log)
	}
	os.WriteFile(filepath.Join(h.dir, "session.json"), []byte(`{"program":["/bin/sh"],"cols":40,"rows":8}`), 0o600)
	var tape bytes.Buffer
	if err := ExportTape(h.dir, &tape); err != nil || !strings.Contains(tape.String(), `Type "x"`) {
		t.Fatalf("export after string ids: %v\n%s", err, tape.String())
	}
}
