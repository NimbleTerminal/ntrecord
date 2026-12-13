package render

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
)

func replacementPNG(t *testing.T, c color.RGBA) (string, string) {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 22, 21))
	draw.Draw(im, im.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	data := base64.StdEncoding.EncodeToString(b.Bytes())
	split := len(data) / 8 * 4
	return fmt.Sprintf("\x1b_Gf=100,q=2,i=43,U=1,c=2,r=1,a=T,m=1;%s\x1b\\", data[:split]), fmt.Sprintf("\x1b_Gq=2,m=0;%s\x1b\\", data[split:])
}

func seedImage(t *testing.T, r *Renderer) *image.RGBA {
	t.Helper()
	first, last := replacementPNG(t, color.RGBA{255, 0, 0, 255})
	write(t, r, first+last+"\x1b[38;2;0;0;43m"+placeholderText(0, 0)+placeholderText(0, 1)+"\x1b[0m")
	return frame(t, r)
}

// A same-ID chunked replacement keeps the old image on screen until its final
// chunk, so a recording never samples a blank between chunks.
func TestChunkedImageReplacement(t *testing.T) {
	r := newRenderer(t)
	old := seedImage(t, r)
	pixel(t, old, 5, 5, color.RGBA{255, 0, 0, 255})
	first, last := replacementPNG(t, color.RGBA{0, 255, 0, 255})
	write(t, r, first)
	pixel(t, frame(t, r), 5, 5, color.RGBA{255, 0, 0, 255})
	// A PTY read may also split inside the final APC, not only between APCs.
	write(t, r, last[:len(last)/2])
	pixel(t, frame(t, r), 5, 5, color.RGBA{255, 0, 0, 255})
	write(t, r, last[len(last)/2:])
	pixel(t, frame(t, r), 5, 5, color.RGBA{0, 255, 0, 255})
	pixel(t, old, 5, 5, color.RGBA{255, 0, 0, 255})
}

// Deleting an image leaves its placeholder cells blank at once.
func TestDeletedImageIsBlank(t *testing.T) {
	r := newRenderer(t)
	seedImage(t, r)
	write(t, r, "\x1b_Ga=d,d=I,i=43,q=2\x1b\\")
	pixel(t, frame(t, r), 5, 5, color.RGBA{24, 26, 32, 255})
}
