package render

import "testing"

// Any single printable character is a key name: a footer that says
// "[</>] mod" must be drivable with key "<" and key ">".
func TestKeyAnySinglePrintableCharacter(t *testing.T) {
	r, e := New(DefaultConfig())
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	for _, k := range []string{"<", ">", "!", "#", "$", "%", "&", "*", "(", ")", "{", "}", "|", "~", ":", "\"", "é"} {
		b, e := r.Key(k)
		if e != nil || string(b) != k {
			t.Errorf("Key(%q) = %q (%v), want %q", k, b, e, k)
		}
	}
	if b, e := r.Key("Alt+<"); e != nil || string(b) != "\x1b<" {
		t.Errorf("Key(Alt+<) = %q (%v)", b, e)
	}
}

func TestKeyControlCharacterIsNotAKeyName(t *testing.T) {
	r, e := New(DefaultConfig())
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if b, e := r.Key("\x01"); e == nil {
		t.Errorf(`Key("\x01") = %q, want an error`, b)
	}
}

// A bare capital is the shifted key, so "U" and "u" reach a program as two
// keys. With a modifier the letter only names the key: tapes write Ctrl+C.
func TestKeyBareCapitalIsShifted(t *testing.T) {
	r, e := New(DefaultConfig())
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	for key, want := range map[string]string{"U": "U", "u": "u", "Z": "Z", "Shift+u": "U", "Shift+U": "U", "Ctrl+C": "\x03", "Ctrl+c": "\x03"} {
		if b, e := r.Key(key); e != nil || string(b) != want {
			t.Errorf("Key(%q) = %q (%v), want %q", key, b, e, want)
		}
	}
}
