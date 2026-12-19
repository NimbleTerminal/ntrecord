// Package liveclient uses ntrecord's live client from outside the module,
// without cgo, against a stand-in server.
package liveclient

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"

	"nimbleterminal.dev/ntrecord/live"
)

// fakeServer answers hello and screen, and refuses everything else.
func fakeServer(t *testing.T) string {
	dir, err := os.MkdirTemp("", "ntl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				for sc.Scan() {
					var req struct {
						ID int    `json:"id"`
						Op string `json:"op"`
					}
					json.Unmarshal(sc.Bytes(), &req)
					resp := map[string]any{"id": req.ID, "ok": true}
					switch req.Op {
					case "hello":
						resp["result"] = live.HelloResult{Protocol: live.Protocol, Cols: 80, Rows: 24}
					case "screen":
						resp["result"] = live.ScreenResult{Rev: 3, Lines: []string{"hello"}, Cursor: live.Cursor{Row: 0, Col: 5, Visible: true}}
					default:
						resp["ok"] = false
						resp["error"] = live.Error{Code: live.CodeBadRequest, Message: "not here"}
					}
					b, _ := json.Marshal(resp)
					conn.Write(append(b, '\n'))
				}
			}()
		}
	}()
	return sock
}

func TestClientWithoutCgo(t *testing.T) {
	ctx := context.Background()
	c, err := live.Dial(ctx, fakeServer(t))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	hi, err := c.Hello(ctx)
	if err != nil || hi.Protocol != live.Protocol || hi.Cols != 80 {
		t.Fatalf("Hello = %+v, %v", hi, err)
	}
	scr, err := c.Screen(ctx, live.ScreenArgs{})
	if err != nil || scr.Lines[0] != "hello" || scr.Cursor.Col != 5 {
		t.Fatalf("Screen = %+v, %v", scr, err)
	}
	if _, err := c.Key(ctx, live.KeyArgs{Keys: []string{"Enter"}}); live.ErrorCode(err) != live.CodeBadRequest {
		t.Fatalf("refused Key: %v", err)
	}
}
