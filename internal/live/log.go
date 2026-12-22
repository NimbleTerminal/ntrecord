package live

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

// LogEntry is one line of control.jsonl: a request, its response, and the
// revision before and after. ScreenBefore and ScreenAfter are the screen text
// around an input op, which tape export uses to wait for what the input changed.
type LogEntry struct {
	At           time.Duration
	Conn         int
	Request      Request
	Response     Response
	RevBefore    uint64
	RevAfter     uint64
	ScreenBefore []string
	ScreenAfter  []string
}

// Log writes control.jsonl. It is safe for concurrent use.
type Log struct {
	mu sync.Mutex
	f  *os.File
}

// OpenLog creates path.
func OpenLog(path string) (*Log, error) {
	f, err := createPrivate(path)
	if err != nil {
		return nil, err
	}
	return &Log{f: f}, nil
}

type logLine struct {
	T            float64         `json:"t"`
	Conn         int             `json:"conn"`
	ID           json.RawMessage `json:"id,omitempty"`
	Op           string          `json:"op"`
	Args         json.RawMessage `json:"args,omitempty"`
	OK           bool            `json:"ok"`
	Error        *Error          `json:"error,omitempty"`
	RevBefore    uint64          `json:"rev_before"`
	RevAfter     uint64          `json:"rev_after"`
	ScreenBefore []string        `json:"screen_before,omitempty"`
	ScreenAfter  []string        `json:"screen_after,omitempty"`
}

// Record appends e.
func (l *Log) Record(e LogEntry) error {
	b, err := json.Marshal(logLine{T: e.At.Seconds(), Conn: e.Conn, ID: e.Request.ID, Op: e.Request.Op, Args: e.Request.Args(),
		OK: e.Response.OK, Error: e.Response.Error, RevBefore: e.RevBefore, RevAfter: e.RevAfter,
		ScreenBefore: e.ScreenBefore, ScreenAfter: e.ScreenAfter})
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.f.Write(append(b, '\n'))
	return err
}

// Close closes the log.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}
