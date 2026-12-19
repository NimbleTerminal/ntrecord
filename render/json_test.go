package render

import (
	"encoding/json"
	"testing"
)

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLiveTypesJSON(t *testing.T) {
	cases := []struct {
		v    any
		want string
	}{
		{Cursor{Row: 1, Col: 2, Visible: true}, `{"row":1,"col":2,"visible":true}`},
		{Run{Col: 0, Len: 2, Text: "AB", Style: Style{FG: Color{Kind: ColorPalette, Index: 1}, Bold: true}}, `{"col":0,"len":2,"text":"AB","style":{"fg":{"idx":1},"bold":true}}`},
		{Run{Col: 3, Len: 1, Text: "C", Style: Style{BG: Color{Kind: ColorRGB, R: 1, G: 2, B: 3}}}, `{"col":3,"len":1,"text":"C","style":{"bg":{"rgb":"#010203"}}}`},
		{Run{Col: 4, Len: 1, Text: " "}, `{"col":4,"len":1,"text":" ","style":{}}`},
		{Placement{ID: 7, Row: 1, Col: 2, Rows: 3, Cols: 4, PixelWidth: 10, PixelHeight: 20, Hash: "sha256:ab"}, `{"id":7,"row":1,"col":2,"rows":3,"cols":4,"pixel_width":10,"pixel_height":20,"hash":"sha256:ab"}`},
		{ProgramStatus{ID: "job", State: "blocked", App: "agent"}, `{"id":"job","state":"blocked","app":"agent"}`},
	}
	for _, c := range cases {
		if got := mustJSON(t, c.v); got != c.want {
			t.Errorf("%T:\n got %s\nwant %s", c.v, got, c.want)
		}
	}
}
