// Package colors reads Linear's own colors (each workflow state has one,
// like "#f2c94c") from hex and makes them readable as text on a dark
// background.
package colors

import (
	"math"
	"strconv"

	"github.com/delianides/linear-tui/internal/model"
)

// ParseHex reads "#RRGGBB" (or without the #); nil for anything else,
// including "".
func ParseHex(s string) *model.RGB {
	hex := s
	if len(hex) > 0 && hex[0] == '#' {
		hex = hex[1:]
	}
	if len(hex) != 6 {
		return nil
	}
	var out model.RGB
	for i := range out {
		v, err := strconv.ParseUint(hex[i*2:i*2+2], 16, 8)
		if err != nil {
			return nil
		}
		out[i] = uint8(v)
	}
	return &out
}

// minLuminance is the line below which text gets hard to pick out against a
// dark background. Linear's red (#eb5757) sits just above it and stays as
// it is.
const minLuminance = 0.2

// Readable lightens a color toward white until it's bright enough to read
// on a dark terminal. Linear picks some state colors (a deep teal, a dark
// green) for small icons, and as text they'd almost vanish.
func Readable(c model.RGB) model.RGB {
	out := c
	for step := 0; luminance(out) < minLuminance && step < 10; step++ {
		for i, ch := range out {
			// Saturate: a full channel (pure blue) has nowhere left to go.
			out[i] = uint8(min(255, int(ch)+int(255-ch)/10+1))
		}
	}
	return out
}

// luminance is how bright a color looks, from 0 (black) to 1 (white): the
// WCAG "relative luminance", which weighs green most because eyes do.
func luminance(c model.RGB) float32 {
	return 0.2126*linear(c[0]) + 0.7152*linear(c[1]) + 0.0722*linear(c[2])
}

// linear undoes sRGB's gamma curve, so channels add up the way light does.
func linear(ch uint8) float32 {
	v := float32(ch) / 255
	if v <= 0.04045 {
		return v / 12.92
	}
	return float32(math.Pow(float64((v+0.055)/1.055), 2.4))
}
