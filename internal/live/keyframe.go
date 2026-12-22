package live

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"nimbleterminal.dev/ntrecord/internal/record"
	"nimbleterminal.dev/ntrecord/render"
)

// Keyframe is a self-contained snapshot of the screen. Nothing in it depends
// on the terminal engine: colors are as the program set them, images are
// referenced by content hash. Cursor, runs, images and statuses have the
// protocol's shapes.
type Keyframe struct {
	V         int      `json:"v"`
	Rev       uint64   `json:"rev"`
	T         float64  `json:"t"`
	Cols      int      `json:"cols"`
	Rows      int      `json:"rows"`
	Cursor    Cursor   `json:"cursor"`
	Title     string   `json:"title"`
	AltScreen bool     `json:"alt_screen"`
	Lines     []string `json:"lines"`
	Runs      [][]Run  `json:"runs"`
	Images    []Image  `json:"images,omitempty"`
	Status    []Status `json:"status,omitempty"`
}

// keyframer writes numbered keyframes into dir/keyframes and image blobs into
// dir/keyframes/images, once per content hash.
type keyframer struct {
	mu      sync.Mutex
	dir     string
	n       int
	lastRev uint64
	wrote   bool
}

func newKeyframer(dir string) *keyframer { return &keyframer{dir: dir} }

// periodic writes a keyframe unless the screen is unchanged since the last one.
func (k *keyframer) periodic(s *record.Session) {
	k.mu.Lock()
	skip := k.wrote && s.Rev() == k.lastRev
	k.mu.Unlock()
	if !skip {
		k.write(s)
	}
}

func (k *keyframer) write(s *record.Session) (KeyframeResult, *Error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	kdir := filepath.Join(k.dir, "keyframes")
	if err := privateDir(kdir); err != nil {
		return KeyframeResult{}, Errorf(CodeInternal, "%v", err)
	}
	if err := privateDir(filepath.Join(kdir, "images")); err != nil {
		return KeyframeResult{}, Errorf(CodeInternal, "%v", err)
	}
	var kf Keyframe
	var ansi strings.Builder
	err := s.View(func(r *render.Renderer, rev uint64) error {
		kf = Keyframe{V: 1, Rev: rev, T: s.Elapsed().Seconds(), Cols: r.Cols, Rows: r.Rows, Title: r.Title()}
		lines, runs, err := r.Cells(0, 0, 0, 0)
		if err != nil {
			return err
		}
		kf.Lines = lines
		cur, err := r.Cursor()
		if err != nil {
			return err
		}
		kf.Cursor = wireCursor(cur)
		if kf.AltScreen, err = r.AltScreen(); err != nil {
			return err
		}
		kf.Status = wireStatuses(r.ProgramStatuses())
		kf.Runs = wireRuns(runs)
		ps, err := r.Placements()
		if err != nil {
			return err
		}
		kf.Images = wireImages(ps)
		for _, p := range ps {
			hexsum := strings.TrimPrefix(p.Hash, "sha256:")
			if _, err := hex.DecodeString(hexsum); err != nil {
				continue
			}
			path := filepath.Join(kdir, "images", hexsum+".png")
			if _, err := os.Stat(path); err == nil {
				continue
			}
			img, err := r.PlacementImage(p)
			if err != nil {
				return err
			}
			f, err := createPrivate(path)
			if err != nil {
				return err
			}
			err = png.Encode(f, img)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
		redraw(&ansi, kf, runs)
		return nil
	})
	if err != nil {
		return KeyframeResult{}, Errorf(CodeInternal, "keyframe: %v", err)
	}
	k.n++
	base := filepath.Join(kdir, fmt.Sprintf("%06d", k.n))
	data, _ := json.Marshal(kf)
	if err := writePrivate(base+".json", data); err != nil {
		return KeyframeResult{}, Errorf(CodeInternal, "%v", err)
	}
	if err := writePrivate(base+".ansi", []byte(ansi.String())); err != nil {
		return KeyframeResult{}, Errorf(CodeInternal, "%v", err)
	}
	k.lastRev, k.wrote = kf.Rev, true
	return KeyframeResult{Path: base + ".json", Rev: kf.Rev}, nil
}

// redraw writes ANSI that recreates the screen's text and styles from scratch
// on a terminal of the same size: reset, clear, each run at its position with
// its SGR, then the cursor. It does not enter the alternate screen or resend images.
func redraw(b *strings.Builder, kf Keyframe, runs [][]render.Run) {
	b.WriteString("\x1b[0m\x1b[2J\x1b[H")
	for row, line := range runs {
		for _, run := range line {
			fmt.Fprintf(b, "\x1b[%d;%dH\x1b[%sm%s\x1b[0m", row+1, run.Col+1, sgr(run.Style), run.Text)
		}
	}
	fmt.Fprintf(b, "\x1b[%d;%dH", kf.Cursor.Row+1, kf.Cursor.Col+1)
	if kf.Cursor.Visible {
		b.WriteString("\x1b[?25h")
	} else {
		b.WriteString("\x1b[?25l")
	}
}

func sgr(s render.Style) string {
	codes := []string{"0"}
	add := func(on bool, c string) {
		if on {
			codes = append(codes, c)
		}
	}
	add(s.Bold, "1")
	add(s.Faint, "2")
	add(s.Italic, "3")
	add(s.Underline, "4")
	add(s.Blink, "5")
	add(s.Inverse, "7")
	add(s.Invisible, "8")
	add(s.Strikethrough, "9")
	color := func(c render.Color, base, bright, ext int) {
		switch c.Kind {
		case render.ColorPalette:
			switch {
			case c.Index < 8:
				codes = append(codes, strconv.Itoa(base+int(c.Index)))
			case c.Index < 16:
				codes = append(codes, strconv.Itoa(bright+int(c.Index)-8))
			default:
				codes = append(codes, fmt.Sprintf("%d;5;%d", ext, c.Index))
			}
		case render.ColorRGB:
			codes = append(codes, fmt.Sprintf("%d;2;%d;%d;%d", ext, c.R, c.G, c.B))
		}
	}
	color(s.FG, 30, 90, 38)
	color(s.BG, 40, 100, 48)
	return strings.Join(codes, ";")
}
