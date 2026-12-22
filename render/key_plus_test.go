package render

import "testing"

// "+" separates a chord's parts and is a key itself.
func TestKeyPlus(t *testing.T) {
	r, e := New(DefaultConfig())
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	for key, want := range map[string]string{"+": "+", "Alt++": "\x1b+", "Shift++": "+"} {
		if b, e := r.Key(key); e != nil || string(b) != want {
			t.Errorf("Key(%q) = %q (%v), want %q", key, b, e, want)
		}
	}
	if b, e := r.Key("Ctrl++"); e != nil || len(b) == 0 {
		t.Errorf("Key(Ctrl++) = %q (%v), want bytes", b, e)
	}
	for _, key := range []string{"", "++", "a++", "Ctrl+", "Ctrl+++"} {
		if b, e := r.Key(key); e == nil {
			t.Errorf("Key(%q) = %q, want an error", key, b)
		}
	}
}
