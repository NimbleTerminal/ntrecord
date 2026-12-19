package render

import (
	"errors"
	"testing"
)

func TestMouseOffByDefault(t *testing.T) {
	r := newRenderer(t)
	if _, err := r.Mouse("click", 2, 4, 1, 0); !errors.Is(err, ErrMouseOff) {
		t.Fatalf("err = %v", err)
	}
}

func TestMouseSGR(t *testing.T) {
	r := newRenderer(t)
	write(t, r, "\x1b[?1000h\x1b[?1006h")
	b, err := r.Mouse("click", 2, 4, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != "\x1b[<0;5;3M\x1b[<0;5;3m" {
		t.Fatalf("click = %q", got)
	}
}

func TestMouseScroll(t *testing.T) {
	r := newRenderer(t)
	write(t, r, "\x1b[?1000h\x1b[?1006h")
	b, err := r.Mouse("scroll", 0, 0, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != "\x1b[<64;1;1M" {
		t.Fatalf("scroll = %q", got)
	}
}

func TestMouseBadAction(t *testing.T) {
	r := newRenderer(t)
	write(t, r, "\x1b[?1000h")
	if _, err := r.Mouse("wiggle", 0, 0, 1, 0); err == nil {
		t.Fatal("accepted an unknown action")
	}
}
