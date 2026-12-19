package render

import (
	"errors"
	"fmt"

	vt "go.mitchellh.com/libghostty"
)

// ErrMouseOff means the program has not enabled mouse reporting, so a mouse
// event would not reach it.
var ErrMouseOff = errors.New("render: the program has not enabled mouse reporting")

// Mouse encodes a mouse event at a cell (0-based row and col) in the format and
// tracking mode the program enabled. action is click (press then release),
// down, up, move or scroll; button is 1 (left), 2 (middle) or 3 (right); scroll
// uses delta (negative scrolls up), one wheel event per step.
func (r *Renderer) Mouse(action string, row, col, button, delta int) ([]byte, error) {
	tracking, err := r.term.MouseTracking()
	if err != nil {
		return nil, err
	}
	if !tracking {
		return nil, ErrMouseOff
	}
	enc, err := vt.NewMouseEncoder()
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	if err = enc.SetFromTerminal(r.term); err != nil {
		return nil, err
	}
	if err = enc.SetSize(vt.MouseEncoderSize{ScreenWidth: uint32(r.Width), ScreenHeight: uint32(r.Height),
		CellWidth: uint32(r.CellWidth), CellHeight: uint32(r.CellHeight)}); err != nil {
		return nil, err
	}
	ev, err := vt.NewMouseEvent()
	if err != nil {
		return nil, err
	}
	defer ev.Close()
	pos := vt.MousePosition{X: float32(col*r.CellWidth + r.CellWidth/2), Y: float32(row*r.CellHeight + r.CellHeight/2)}
	if err = ev.SetPosition(pos); err != nil {
		return nil, err
	}
	var out []byte
	send := func(a vt.MouseAction, b vt.MouseButton, set bool) error {
		if e := ev.SetAction(a); e != nil {
			return e
		}
		if set {
			if e := ev.SetButton(b); e != nil {
				return e
			}
		} else if e := ev.ClearButton(); e != nil {
			return e
		}
		bytes, e := enc.Encode(ev)
		out = append(out, bytes...)
		return e
	}
	btn := map[int]vt.MouseButton{1: vt.MouseButtonLeft, 2: vt.MouseButtonMiddle, 3: vt.MouseButtonRight}[button]
	switch action {
	case "click":
		if btn == 0 {
			return nil, fmt.Errorf("render: mouse button %d: want 1, 2 or 3", button)
		}
		if err = send(vt.MouseActionPress, btn, true); err == nil {
			err = send(vt.MouseActionRelease, btn, true)
		}
	case "down", "up":
		if btn == 0 {
			return nil, fmt.Errorf("render: mouse button %d: want 1, 2 or 3", button)
		}
		a := vt.MouseActionPress
		if action == "up" {
			a = vt.MouseActionRelease
		}
		err = send(a, btn, true)
	case "move":
		err = send(vt.MouseActionMotion, btn, btn != 0)
	case "scroll":
		wheel, n := vt.MouseButtonFive, delta
		if delta < 0 {
			wheel, n = vt.MouseButtonFour, -delta
		}
		for i := 0; i < n && err == nil; i++ {
			err = send(vt.MouseActionPress, wheel, true)
		}
	default:
		return nil, fmt.Errorf("render: mouse action %q: want click, down, up, move or scroll", action)
	}
	return out, err
}
