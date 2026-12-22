package live

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecodeRequestTopLevelArgs(t *testing.T) {
	req, err := DecodeRequest([]byte(`{"id":1,"op":"key","keys":["Down","Ctrl+C"],"repeat":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(req.ID) != "1" || req.Op != "key" {
		t.Fatalf("req = %+v", req)
	}
	var a KeyArgs
	if err := req.Bind(&a); err != nil {
		t.Fatal(err)
	}
	if strings.Join(a.Keys, ",") != "Down,Ctrl+C" || a.Repeat != 2 {
		t.Fatalf("args = %+v", a)
	}
}

func TestBindRejectsUnknownField(t *testing.T) {
	req, _ := DecodeRequest([]byte(`{"id":2,"op":"type","text":"x","bogus":1}`))
	var a TypeArgs
	err := req.Bind(&a)
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("err = %v", err)
	}
}

func TestDecodeRequestNeedsOp(t *testing.T) {
	if _, err := DecodeRequest([]byte(`{"id":3}`)); err == nil {
		t.Fatal("accepted a request with no op")
	}
	if _, err := DecodeRequest([]byte(`not json`)); err == nil {
		t.Fatal("accepted garbage")
	}
}

func TestDurationJSON(t *testing.T) {
	var a WaitArgs
	req, _ := DecodeRequest([]byte(`{"id":4,"op":"wait","stable":"300ms","timeout":"5s"}`))
	if err := req.Bind(&a); err != nil {
		t.Fatal(err)
	}
	if time.Duration(a.Stable) != 300*time.Millisecond || time.Duration(*a.Timeout) != 5*time.Second {
		t.Fatalf("args = %+v", a)
	}
	b, _ := json.Marshal(Duration(1500 * time.Millisecond))
	if string(b) != `"1.5s"` {
		t.Fatalf("marshal = %s", b)
	}
}

func TestLogLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.jsonl")
	l, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := DecodeRequest([]byte(`{"id":1,"op":"type","text":"hi"}`))
	l.Record(LogEntry{At: time.Second, Conn: 3, Request: req, Response: Response{ID: req.ID, OK: true}, RevBefore: 4, RevAfter: 5, ScreenAfter: []string{"hi"}})
	l.Record(LogEntry{At: 2 * time.Second, Conn: 3, Request: req, Response: Response{ID: req.ID, Error: &Error{Code: CodeTimeout, Message: "x"}}, RevBefore: 5, RevAfter: 5})
	l.Close()
	f, _ := os.Open(path)
	defer f.Close()
	sc := bufio.NewScanner(f)
	var lines []map[string]any
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, m)
	}
	if len(lines) != 2 || lines[0]["op"] != "type" || lines[0]["ok"] != true || lines[0]["rev_after"] != float64(5) || lines[1]["error"] == nil {
		t.Fatalf("lines = %v", lines)
	}
	if args, _ := lines[0]["args"].(map[string]any); args["text"] != "hi" {
		t.Fatalf("args not logged: %v", lines[0])
	}
}
