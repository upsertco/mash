package emoji

import "testing"

func TestGlyph(t *testing.T) {
	if g, ok := Glyph("+1"); !ok || g != "👍" {
		t.Errorf("Glyph(+1) = %q, %v", g, ok)
	}
	if _, ok := Glyph("ack"); ok {
		t.Error("Glyph(ack) should be unknown")
	}
}

func TestFromConfig(t *testing.T) {
	tests := []struct{ in, want string }{
		{"👍", "+1"},
		{"thumbsup", "+1"},
		{":tada:", "tada"},
		{"❤", "heart"},
		{"❤️", "heart"},
	}
	for _, tt := range tests {
		if e, ok := FromConfig(tt.in); !ok || e.Name != tt.want {
			t.Errorf("FromConfig(%q) = %+v, %v; want %q", tt.in, e, ok, tt.want)
		}
	}
	if _, ok := FromConfig("not-an-emoji"); ok {
		t.Error("not-an-emoji should be unknown")
	}
	for _, d := range Defaults() {
		if _, ok := FromConfig(d); !ok {
			t.Errorf("default %q is unknown", d)
		}
	}
}
