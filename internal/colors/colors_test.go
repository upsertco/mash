package colors

import (
	"testing"

	"github.com/delianides/linear-tui/internal/model"
)

func TestParseHex(t *testing.T) {
	tests := []struct {
		in   string
		want *model.RGB
	}{
		{"#f2c94c", &model.RGB{0xf2, 0xc9, 0x4c}},
		{"FC7840", &model.RGB{0xFC, 0x78, 0x40}},
		{"", nil},
		{"#fff", nil},
		{"#gg0000", nil},
		{"#+10000", nil},
	}
	for _, tt := range tests {
		got := ParseHex(tt.in)
		if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
			t.Errorf("ParseHex(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestReadableKeepsBrightColorsAndLiftsDarkOnes(t *testing.T) {
	yellow := model.RGB{0xf2, 0xc9, 0x4c}
	if got := Readable(yellow); got != yellow {
		t.Errorf("Readable(yellow) = %v, want unchanged", got)
	}
	red := model.RGB{0xeb, 0x57, 0x57}
	if got := Readable(red); got != red {
		t.Errorf("Readable(red) = %v, want unchanged", got)
	}

	teal := model.RGB{0x0f, 0x74, 0x88}
	lifted := Readable(teal)
	if luminance(lifted) < minLuminance {
		t.Errorf("Readable(teal) = %v, still too dark", lifted)
	}
	// Still teal: blue and green lead, red trails.
	if !(lifted[2] > lifted[0] && lifted[1] > lifted[0]) {
		t.Errorf("Readable(teal) = %v, no longer teal", lifted)
	}
}

func TestReadableDoesNotWrapAFullChannel(t *testing.T) {
	blue := Readable(model.RGB{0, 0, 255})
	if blue[2] != 255 {
		t.Errorf("Readable(blue) = %v, blue channel wrapped", blue)
	}
	if luminance(blue) < minLuminance {
		t.Errorf("Readable(blue) = %v, still too dark", blue)
	}
}
