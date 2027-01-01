package render

import (
	"bytes"
	"fmt"
	"image/png"

	vt "go.mitchellh.com/libghostty"
	syspng "go.mitchellh.com/libghostty/sys/png"
)

// imageStorageLimit is how many bytes of decoded Kitty images a screen keeps.
const imageStorageLimit = 64 * 1024 * 1024

// decodePNG decodes a Kitty image sent as PNG. libghostty checks only the
// decoded size, and a few kilobytes of PNG can declare gigabytes of pixels, so
// one too big to be stored is refused from its header, before any is allocated.
func decodePNG(data []byte) (*vt.SysImage, error) {
	c, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("png header: %w", err)
	}
	if uint64(c.Width)*uint64(c.Height) > imageStorageLimit/4 { // 4 bytes a pixel
		return nil, fmt.Errorf("png is %dx%d pixels, over the %d MiB image limit", c.Width, c.Height, imageStorageLimit>>20)
	}
	return syspng.Decode(data)
}
