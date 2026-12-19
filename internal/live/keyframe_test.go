package live

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nimbleterminal.dev/ntrecord/internal/renderconfig"
	"nimbleterminal.dev/ntrecord/internal/tape"
	"nimbleterminal.dev/ntrecord/render"
)

func TestKeyframeJSONShape(t *testing.T) {
	h := startServer(t, `printf '\033]2;kf\007\033[31mred\033[0m \033[38;2;1;2;3mrgb\033[0m plain'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "plain", "timeout": "5s"})
	m := c.ok("keyframe", nil)
	data, err := os.ReadFile(m["path"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var kf map[string]any
	if err := json.Unmarshal(data, &kf); err != nil {
		t.Fatal(err)
	}
	if kf["v"] != float64(1) || kf["title"] != "kf" || kf["cols"] != float64(40) {
		t.Fatalf("keyframe = %v", kf)
	}
	s := string(data)
	for _, want := range []string{`"fg":{"idx":1}`, `"fg":{"rgb":"#010203"}`, `"text":"red"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("keyframe lacks %s:\n%s", want, s)
		}
	}
	if strings.Contains(s, `"fg":null`) {
		t.Fatal("default colors should be absent, not null")
	}
}

func TestKeyframeANSIRoundTrip(t *testing.T) {
	h := startServer(t, `printf 'line one\r\n\033[1;32mgreen bold\033[0m and plain\r\n  indented 字'; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "字", "timeout": "5s"})
	m := c.ok("keyframe", nil)
	ansi, err := os.ReadFile(strings.TrimSuffix(m["path"].(string), ".json") + ".ansi")
	if err != nil {
		t.Fatal(err)
	}
	cfg := tape.DefaultConfig()
	cfg.Cols, cfg.Rows = 40, 8
	r, err := render.New(renderconfig.FromTape(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Write(ansi); err != nil {
		t.Fatal(err)
	}
	got, _ := r.Text("Screen")
	var screen []string
	for _, l := range c.ok("screen", nil)["lines"].([]any) {
		screen = append(screen, l.(string))
	}
	want := strings.Join(trimTrailing(screen), "\n")
	if got != want {
		t.Fatalf("replayed screen:\n%q\nwant:\n%q", got, want)
	}
	_, runs, _ := r.Cells(1, 0, 1, 0)
	if !runs[0][0].Style.Bold || runs[0][0].Style.FG.Index != 2 {
		t.Fatalf("style lost in the redraw: %+v", runs[0][0])
	}
}

func TestKeyframeImagesStoredOnce(t *testing.T) {
	apc, err := filepath.Abs("../../render/testdata/kitty.apc")
	if err != nil {
		t.Fatal(err)
	}
	h := startServer(t, `cat "`+apc+`"; sleep 30`, false)
	c := h.dial()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if imgs := c.ok("images", nil)["images"]; imgs != nil && len(imgs.([]any)) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	c.ok("keyframe", nil)
	c.ok("keyframe", nil)
	files, _ := filepath.Glob(filepath.Join(h.dir, "keyframes", "images", "*.png"))
	if len(files) != 1 {
		t.Fatalf("image files = %v", files)
	}
}

func TestPeriodicKeyframesSkipUnchanged(t *testing.T) {
	h := startServer(t, `printf still; sleep 30`, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "still", "timeout": "5s"})
	h.sv.keyframes.periodic(h.s)
	h.sv.keyframes.periodic(h.s)
	files, _ := filepath.Glob(filepath.Join(h.dir, "keyframes", "*.json"))
	if len(files) != 1 {
		t.Fatalf("keyframes = %v (an unchanged screen should not get a second one)", files)
	}
}
