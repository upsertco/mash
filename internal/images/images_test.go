package images

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
)

func TestPNGPassesThroughWithSizeFromHeader(t *testing.T) {
	// Just a PNG header claiming 3x2.
	header := pngSignature + "\x00\x00\x00\x0dIHDR\x00\x00\x00\x03\x00\x00\x00\x02\x08\x06\x00\x00\x00"
	e, err := Encode([]byte(header))
	if err != nil {
		t.Fatal(err)
	}
	if e.Width != 3 || e.Height != 2 {
		t.Errorf("size = %dx%d, want 3x2", e.Width, e.Height)
	}
	if !strings.HasPrefix(e.Base64, "iVBORw0KGgo") {
		t.Errorf("base64 = %q, want the PNG signature", e.Base64[:12])
	}
}

func TestGarbageIsAnError(t *testing.T) {
	if _, err := Encode([]byte("not an image at all")); err == nil {
		t.Fatal("want an error")
	}
}

func TestTooBigIsAnError(t *testing.T) {
	if _, err := Encode(make([]byte, MaxBytes+1)); err != ErrTooBig {
		t.Fatalf("err = %v, want ErrTooBig", err)
	}
}

func testImage(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x * 40), uint8(y * 40), 200, 255})
		}
	}
	return img
}

func TestJPEGAndGIFAreReencodedAsPNG(t *testing.T) {
	var j, g bytes.Buffer
	if err := jpeg.Encode(&j, testImage(5, 4), nil); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&g, testImage(5, 4), nil); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"jpeg": j.Bytes(), "gif": g.Bytes()} {
		e, err := Encode(b)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if e.Width != 5 || e.Height != 4 {
			t.Errorf("%s: size = %dx%d, want 5x4", name, e.Width, e.Height)
		}
		raw, err := base64.StdEncoding.DecodeString(e.Base64)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width != 5 || cfg.Height != 4 {
			t.Errorf("%s: not a 5x4 PNG: %v %+v", name, err, cfg)
		}
	}
}

func TestDiacriticsTable(t *testing.T) {
	if len(diacritics) != 297 {
		t.Fatalf("len = %d, want 297", len(diacritics))
	}
	// Known entries from kitty's rowcolumn-diacritics.txt.
	for i, want := range map[int]rune{0: 0x0305, 1: 0x030D, 2: 0x030E, 3: 0x0310, 4: 0x0312, 9: 0x034A, 12: 0x0350, 296: 0x1D244} {
		if diacritics[i] != want {
			t.Errorf("diacritics[%d] = %U, want %U", i, diacritics[i], want)
		}
	}
	// And the same table x/ansi ships.
	for i, r := range diacritics {
		if k := kitty.Diacritic(i); k != r {
			t.Errorf("diacritics[%d] = %U, x/ansi has %U", i, r, k)
		}
	}
}

func TestRowsAreColsCellsWide(t *testing.T) {
	for _, id := range []uint32{16, 1<<24 | 200} {
		rows := Rows(id, 40, 3)
		if len(rows) != 3 {
			t.Fatalf("got %d rows", len(rows))
		}
		for i, r := range rows {
			if w := ansi.StringWidth(r); w != 40 {
				t.Errorf("id %d row %d: ansi.StringWidth = %d, want 40", id, i, w)
			}
			if w := ansi.StringWidthWc(r); w != 40 {
				t.Errorf("id %d row %d: ansi.StringWidthWc = %d, want 40", id, i, w)
			}
			if w := lipgloss.Width(r); w != 40 {
				t.Errorf("id %d row %d: lipgloss.Width = %d, want 40", id, i, w)
			}
		}
	}
}

// What Bubble Tea's renderer does with a row: every placeholder lands in its
// own one-wide cell, keeping its marks and the id's color.
func TestRowsSurviveTheRenderer(t *testing.T) {
	const id = 1<<24 | 77
	row := Rows(id, 5, 3)[2]
	for _, method := range []ansi.Method{ansi.WcWidth, ansi.GraphemeWidth} {
		scr := uv.NewScreenBuffer(10, 1)
		scr.Method = method
		uv.NewStyledString(row).Draw(scr, scr.Bounds())
		for x := range 5 {
			c := scr.CellAt(x, 0)
			if c == nil || c.Width != 1 {
				t.Fatalf("cell %d: %+v, want width 1", x, c)
			}
			want := string([]rune{Placeholder, diacritics[2], diacritics[x], diacritics[1]})
			if c.Content != want {
				t.Errorf("cell %d content = %q, want %q", x, c.Content, want)
			}
			if c.Style.Fg != ansi.IndexedColor(77) {
				t.Errorf("cell %d fg = %v, want color 77", x, c.Style.Fg)
			}
		}
		if c := scr.CellAt(5, 0); c != nil && c.Content != " " && c.Content != "" {
			t.Errorf("cell 5 = %q, want empty", c.Content)
		}
	}
}

func TestRowsLayoutAndClamp(t *testing.T) {
	r := Rows(42, 2, 2)
	want := "\x1b[38;5;42m" + "\U0010EEEE\u0305\u0305" + "\U0010EEEE\u0305\u030D" + "\x1b[39m"
	if r[0] != want {
		t.Errorf("row 0 = %q, want %q", r[0], want)
	}
	if got := len(Rows(42, 1000, 1000)); got != MaxCells {
		t.Errorf("rows = %d, want clamped to %d", got, MaxCells)
	}
	if got := Rows(42, 0, 0); len(got) != 0 {
		t.Errorf("empty grid gave %d rows", len(got))
	}
}

func TestIDs(t *testing.T) {
	var a IDs
	seen := map[uint32]bool{}
	for i := range idsPerHigh * 256 {
		id := a.Next()
		if lo := id & 0xff; lo < 16 {
			t.Fatalf("id %d (#%d): low byte %d < 16", id, i, lo)
		}
		if id&0x00ffff00 != 0 {
			t.Fatalf("id %#x uses the middle bytes", id)
		}
		if seen[id] {
			t.Fatalf("id %#x repeated after %d", id, i)
		}
		seen[id] = true
	}
	if first := (&IDs{}).Next(); first != 16 {
		t.Errorf("first id = %d, want 16", first)
	}
	if again := a.Next(); again != 16 {
		t.Errorf("after wrapping: %d, want 16", again)
	}
}

func TestTransmitChunks(t *testing.T) {
	data := strings.Repeat("A", chunkSize*2+10)
	seq := Transmit(7, Encoded{Base64: data, Width: 10, Height: 10}, 12, 5)
	parts := strings.Split(strings.TrimSuffix(seq, "\x1b\\"), "\x1b\\")
	if len(parts) != 3 {
		t.Fatalf("got %d chunks, want 3", len(parts))
	}
	wantHead := []string{
		"\x1b_Ga=T,U=1,f=100,t=d,i=7,p=1,c=12,r=5,q=2,m=1;",
		"\x1b_Gq=2,m=1;",
		"\x1b_Gq=2,m=0;",
	}
	var got strings.Builder
	for i, p := range parts {
		if !strings.HasPrefix(p, wantHead[i]) {
			t.Errorf("chunk %d starts %q, want %q", i, p[:min(len(p), 60)], wantHead[i])
		}
		got.WriteString(strings.TrimPrefix(p, wantHead[i]))
	}
	if got.String() != data {
		t.Error("payload doesn't round-trip")
	}

	small := Transmit(7, Encoded{Base64: "QUJD"}, 1, 1)
	if small != "\x1b_Ga=T,U=1,f=100,t=d,i=7,p=1,c=1,r=1,q=2,m=0;QUJD\x1b\\" {
		t.Errorf("single chunk = %q", small)
	}
}

func TestPlaceAndDelete(t *testing.T) {
	if got := Place(9, 30, 4); got != "\x1b_Ga=p,U=1,i=9,p=1,c=30,r=4,q=2\x1b\\" {
		t.Errorf("Place = %q", got)
	}
	if got := PlaceAt(9, 3, 30, 4); got != "\x1b_Ga=p,U=1,i=9,p=3,c=30,r=4,q=2\x1b\\" {
		t.Errorf("PlaceAt = %q", got)
	}
	if got := Delete(1, 2); got != "\x1b_Ga=d,d=I,i=1,q=2\x1b\\\x1b_Ga=d,d=I,i=2,q=2\x1b\\" {
		t.Errorf("Delete = %q", got)
	}
}

// A placement's cells carry its id as their underline color, through the
// renderer too; placement 0 (and one too big to name) leaves it unset.
func TestPlacementRowsNameTheirPlacement(t *testing.T) {
	r := PlacementRows(42, 2, 1, 1)[0]
	want := "\x1b[38;5;42m\x1b[58;5;2m" + "\U0010EEEE̅̅" + "\x1b[39m\x1b[59m"
	if r != want {
		t.Errorf("row = %q, want %q", r, want)
	}
	for _, p := range []uint32{0, MaxPlacement + 1} {
		if got, plain := PlacementRows(42, p, 1, 1)[0], Rows(42, 1, 1)[0]; got != plain {
			t.Errorf("placement %d: %q, want %q", p, got, plain)
		}
	}
	scr := uv.NewScreenBuffer(4, 1)
	uv.NewStyledString(PlacementRows(77, 9, 3, 1)[0]).Draw(scr, scr.Bounds())
	for x := range 3 {
		if c := scr.CellAt(x, 0); c == nil || c.Style.UnderlineColor != ansi.IndexedColor(9) || c.Style.Underline != uv.UnderlineNone {
			t.Errorf("cell %d: %+v", x, c)
		}
	}
	if w := ansi.StringWidth(PlacementRows(77, 9, 3, 1)[0]); w != 3 {
		t.Errorf("width %d", w)
	}
}

func TestFit(t *testing.T) {
	cell := CellSize{Width: 10, Height: 20}
	tests := []struct {
		name             string
		w, h, maxCols    int
		cell             CellSize
		wantCols, wantRs int
	}{
		{"shrunk to the width", 1000, 500, 50, cell, 50, 13},  // 50 cols = 500px wide, 250px tall
		{"never enlarged", 100, 40, 50, cell, 10, 2},          // natural size: 10x2 cells
		{"tall images capped", 100, 100000, 50, cell, 1, 297}, // 297 rows = 5940px, so ~1 col
		{"wide pane capped", 10000, 100, 500, cell, 297, 2},
		{"no room", 100, 100, 0, cell, 0, 0},
		{"no pixels", 0, 100, 50, cell, 0, 0},
		{"unknown cell size falls back", 80, 32, 50, CellSize{}, 10, 2},
		{"at least one row", 1000, 1, 50, cell, 50, 1},
	}
	for _, tt := range tests {
		cols, rows := Fit(tt.w, tt.h, tt.maxCols, tt.cell)
		if cols != tt.wantCols || rows != tt.wantRs {
			t.Errorf("%s: Fit = %dx%d, want %dx%d", tt.name, cols, rows, tt.wantCols, tt.wantRs)
		}
	}
}

func TestSupported(t *testing.T) {
	tests := []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{"TERM": "xterm-kitty"}, true},
		{map[string]string{"TERM": "xterm-256color", "KITTY_WINDOW_ID": "1"}, true},
		{map[string]string{"TERM": "xterm-ghostty"}, true},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "ghostty"}, true},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "rex"}, true},
		{map[string]string{"TERM": "xterm-256color", "GHOSTTY_RESOURCES_DIR": "/x"}, true},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "WezTerm", "WEZTERM_PANE": "0"}, false},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal"}, false},
		{map[string]string{"TERM": "tmux-256color", "KITTY_WINDOW_ID": "1"}, false},
		{map[string]string{"TERM": "xterm-kitty", "TMUX": "/tmp/tmux-1/default,1,0"}, false},
		{map[string]string{}, false},
	}
	for _, tt := range tests {
		if got := Supported(func(k string) string { return tt.env[k] }); got != tt.want {
			t.Errorf("Supported(%v) = %v, want %v", tt.env, got, tt.want)
		}
	}
}

func TestCellSizeFromMsg(t *testing.T) {
	if RequestCellSize != "\x1b[16t" {
		t.Errorf("RequestCellSize = %q", RequestCellSize)
	}
	// The terminal's answer, decoded the way Bubble Tea's input reader does.
	var d uv.EventDecoder
	_, ev := d.Decode([]byte("\x1b[6;18;9t"))
	cs, ok := CellSizeFromMsg(ev)
	if !ok || cs != (CellSize{Width: 9, Height: 18}) {
		t.Errorf("CellSizeFromMsg(%#v) = %v, %v; want 9x18", ev, cs, ok)
	}
	if _, ok := CellSizeFromMsg("nope"); ok {
		t.Error("a string isn't a cell size")
	}
}
