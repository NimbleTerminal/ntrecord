package asciicast

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestWriterInputAndMarker(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf, Terminal{Cols: 10, Rows: 2})
	if err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		at   time.Duration
		code string
		data string
	}{{0, "o", "hi"}, {100 * time.Millisecond, "i", "\x1b[B"}, {200 * time.Millisecond, "m", "task 1"}, {300 * time.Millisecond, "o", "ok"}}
	for _, s := range steps {
		switch s.code {
		case "o":
			err = w.Output(s.at, []byte(s.data))
		case "i":
			err = w.Input(s.at, []byte(s.data))
		case "m":
			err = w.Marker(s.at, s.data)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err := NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range steps {
		e, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		if e.Code != want.code || e.Data != want.data || e.At != want.at {
			t.Fatalf("event %+v, want %+v", e, want)
		}
	}
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("extra event: %v", err)
	}
}

func TestWriterInputTimeOrder(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewWriter(&buf, Terminal{Cols: 10, Rows: 2})
	if err := w.Output(time.Second, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := w.Input(time.Millisecond, []byte("y")); err == nil {
		t.Fatal("input before the last event accepted")
	}
}

func TestWriterMarkerNeedsLabel(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewWriter(&buf, Terminal{Cols: 10, Rows: 2})
	if err := w.Marker(0, ""); err == nil {
		t.Fatal("empty marker accepted (End uses the empty marker)")
	}
}

func TestWriterResize(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewWriter(&buf, Terminal{Cols: 10, Rows: 2})
	if err := w.Resize(time.Second, 30, 5); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"r","30x5"]`) {
		t.Fatalf("cast:\n%s", buf.String())
	}
	if err := w.Resize(time.Second, 0, 5); err == nil {
		t.Fatal("Resize to 0 columns succeeded")
	}
}
