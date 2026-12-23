package live

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// placeholderScript sends a 2x1-cell virtual Kitty image (id 3) and shows it
// through Unicode placeholders between "ab" and "cd".
const placeholderScript = `printf '\033_Ga=T,U=1,t=d,f=24,s=1,v=1,c=2,r=1,i=3,q=2;/wAA\033\\'
printf 'ab\033[38;5;3m\364\216\273\256\314\205\314\205\364\216\273\256\033[0mcd\n'
sleep 30`

func TestPlaceholderImagesForAgents(t *testing.T) {
	h := startServer(t, placeholderScript, false)
	c := h.dial()
	c.ok("wait", map[string]any{"text": "cd", "timeout": "5s"})
	scr := c.ok("screen", map[string]any{"cells": true})
	if got := lines(scr); strings.ContainsRune(got, 0x10eeee) || !strings.Contains(got, "ab  cd") {
		t.Fatalf("screen text:\n%s", got)
	}
	runs, _ := json.Marshal(scr["runs"])
	if !strings.Contains(string(runs), `"image":3`) {
		t.Fatalf("runs do not mark the image: %s", runs)
	}
	if scr["images"] != float64(1) {
		t.Errorf("screen counts %v images, want 1", scr["images"])
	}
	imgs := c.ok("images", nil)["images"].([]any)
	if len(imgs) != 1 || imgs[0].(map[string]any)["virtual"] != true {
		t.Fatalf("images = %v", imgs)
	}
	kf := c.ok("keyframe", nil)
	b, err := os.ReadFile(kf["path"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var k Keyframe
	json.Unmarshal(b, &k)
	if len(k.Images) != 1 || !k.Images[0].Virtual || !strings.Contains(string(b), `"image":3`) {
		t.Fatalf("keyframe images = %+v", k.Images)
	}
}

// An app that draws its page as an image looks blank to a reader of text.
func TestWaitTimeoutMentionsImages(t *testing.T) {
	const hint = "1 image on screen is not in this text"
	timeout := func(c *client, args map[string]any) string {
		r := c.call("wait", args)
		if r.Error == nil || r.Error.Code != CodeTimeout {
			t.Fatalf("wait %v: %+v", args, r)
		}
		return r.Error.Message
	}
	c := startServer(t, placeholderScript, false).dial()
	c.ok("wait", map[string]any{"text": "cd", "timeout": "5s"})
	if msg := timeout(c, map[string]any{"text": "drawn", "timeout": "0s"}); !strings.Contains(msg, hint) || !strings.Contains(msg, "shot") {
		t.Errorf("timeout with an image on screen: %s", msg)
	}
	c = startServer(t, `echo text; sleep 30`, false).dial()
	c.ok("wait", map[string]any{"text": "text", "timeout": "5s"})
	if msg := timeout(c, map[string]any{"text": "drawn", "timeout": "0s"}); strings.Contains(msg, "image") {
		t.Errorf("timeout without one: %s", msg)
	}
	if _, ok := c.ok("screen", nil)["images"]; ok {
		t.Error("screen counts images where there are none")
	}
}

func TestImagesEmptyIsList(t *testing.T) {
	h := startServer(t, `sleep 30`, false)
	if imgs, ok := h.dial().ok("images", nil)["images"].([]any); !ok || len(imgs) != 0 {
		t.Fatalf("images on a screen without images: %#v", imgs)
	}
}
