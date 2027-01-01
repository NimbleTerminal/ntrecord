package render

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"runtime"
	"strings"
	"testing"
)

// solidPNG encodes a one-color picture: a few kilobytes at any size.
func solidPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{c, color.Black})); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// sendPNG shows data as image 7 in one cell, in the chunks the protocol asks
// for, and returns the terminal's answer.
func sendPNG(t *testing.T, r *Renderer, data []byte) string {
	t.Helper()
	r.TakeReplies()
	keys, rest := "a=T,f=100,i=7,c=1,r=1,", base64.StdEncoding.EncodeToString(data)
	for rest != "" {
		n := min(4096, len(rest))
		more := 0
		if n < len(rest) {
			more = 1
		}
		write(t, r, fmt.Sprintf("\x1b_G%sm=%d;%s\x1b\\", keys, more, rest[:n]))
		keys, rest = "", rest[n:]
	}
	return string(r.TakeReplies())
}

// A few kilobytes of PNG can declare gigabytes of pixels. One that is over the
// image storage limit could never be shown, so it is refused from its header.
func TestOversizedPNGIsRefusedBeforeDecoding(t *testing.T) {
	r := newRenderer(t)
	data := solidPNG(t, 4097, 4096, color.RGBA{255, 0, 0, 255})
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	reply := sendPNG(t, r, data)
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 4<<20 {
		t.Errorf("a %d-byte PNG allocated %d MiB", len(data), used>>20)
	}
	if !strings.HasPrefix(reply, "\x1b_Gi=7;E") {
		t.Errorf("the program was answered %q, want an error", reply)
	}
	// The terminal goes on working, and shows a picture that fits.
	sendPNG(t, r, solidPNG(t, 8, 8, color.RGBA{0, 255, 0, 255}))
	pixel(t, frame(t, r), 2, 2, color.RGBA{0, 255, 0, 255})
}

// The limit refuses nothing that could be stored: this fills it exactly.
func TestLargestPNGIsShown(t *testing.T) {
	r := newRenderer(t)
	if reply := sendPNG(t, r, solidPNG(t, 4096, 4096, color.RGBA{255, 0, 0, 255})); !strings.HasPrefix(reply, "\x1b_Gi=7;OK") {
		t.Errorf("the program was answered %q, want OK", reply)
	}
	pixel(t, frame(t, r), 2, 2, color.RGBA{255, 0, 0, 255})
}
