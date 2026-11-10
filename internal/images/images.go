// Package images shows pictures in the terminal with the kitty graphics
// protocol, in its Unicode-placeholder mode: the picture is sent to the
// terminal once, and then drawn by printing a grid of ordinary text cells
// (U+10EEEE plus combining marks) that the terminal paints the picture over.
// Because those cells are text, Bubble Tea and lipgloss lay them out, clip
// them and scroll them like any other line.
//
// How the app drives it:
//
//  1. At startup, Supported(os.Getenv) says whether to try at all. When it's
//     false, the preview shows a link line for each image instead.
//  2. Learn the cell size in pixels: CellSizeFromTTY(os.Stdout.Fd()) right
//     away, and tea.Raw(RequestCellSize) from Init; feed every message to
//     CellSizeFromMsg and keep the latest answer. Fall back to DefaultCellSize.
//  3. Download in the background (stop reading at MaxBytes), then Encode, off
//     the Update goroutine. Hand the Encoded back as a message.
//  4. Give each image an id from an IDs allocator, Fit it to the pane width,
//     and return tea.Raw(Transmit(id, enc, cols, rows)) from Update. tea.Raw
//     queues the bytes on the program's output, and they are written ahead of
//     the next frame. That never disturbs the renderer: the sequence draws
//     nothing and leaves the cursor where it was.
//  5. In View, put Rows(id, cols, rows) where the picture goes. Slice those
//     rows to scroll: each one is exactly cols cells wide.
//  6. When the pane width changes, Fit again. If the grid changed, send
//     tea.Raw(Place(id, cols, rows)) and draw the new Rows; the picture data
//     stays in the terminal. A picture drawn at two sizes at once needs a
//     placement per size: PlaceAt makes more, and PlacementRows draws cells
//     that name theirs.
//  7. The terminal forgets every picture while another program has the screen
//     (the editor run with tea.Exec switches screens). When the editor
//     returns, Transmit each picture that has an id again with the same id,
//     from the kept Encoded, so nothing needs downloading twice, and place
//     its other sizes again. Send Delete for pictures that are no longer
//     needed, and before quitting.
package images

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // registers the GIF decoder for image.Decode
	_ "image/jpeg"
	"image/png"
	"strconv"
	"strings"
)

// MaxBytes is the largest image file worth downloading; anything bigger
// isn't worth the memory or the wait.
const MaxBytes = 16 * 1024 * 1024

// maxPixels guards against small files that decode to enormous images.
const maxPixels = 64 * 1024 * 1024

// Encoded is an image ready to send to the terminal.
type Encoded struct {
	// Base64 of a PNG file, which is what the terminal is sent.
	Base64 string
	// Size in pixels.
	Width, Height int
}

// ErrTooBig is returned for files over MaxBytes and images too large to decode.
var ErrTooBig = errors.New("image too big")

// ErrUnsupportedSize is returned for images with no pixels or with a side
// longer than 65535.
var ErrUnsupportedSize = errors.New("unsupported image size")

const pngSignature = "\x89PNG\r\n\x1a\n"

// Encode turns image file bytes into base64 PNG. PNGs pass straight through;
// JPEGs and GIFs are decoded and re-encoded as PNG.
func Encode(b []byte) (Encoded, error) {
	if len(b) > MaxBytes {
		return Encoded{}, ErrTooBig
	}
	if w, h, ok := pngSize(b); ok {
		return Encoded{Base64: base64.StdEncoding.EncodeToString(b), Width: w, Height: h}, nil
	}

	// Check the size before decoding, so a small file can't make us allocate
	// gigabytes.
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return Encoded{}, err
	}
	if !sizeOK(cfg.Width, cfg.Height) {
		return Encoded{}, ErrUnsupportedSize
	}
	if cfg.Width*cfg.Height > maxPixels {
		return Encoded{}, ErrTooBig
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return Encoded{}, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return Encoded{}, err
	}
	return Encoded{
		Base64: base64.StdEncoding.EncodeToString(out.Bytes()),
		Width:  cfg.Width,
		Height: cfg.Height,
	}, nil
}

func sizeOK(w, h int) bool {
	return w > 0 && h > 0 && w <= 65535 && h <= 65535
}

// pngSize reads width and height from a PNG's header; ok is false if b isn't
// a PNG. The first chunk is always IHDR: width and height are big-endian
// uint32s at byte offsets 16 and 20.
func pngSize(b []byte) (w, h int, ok bool) {
	if len(b) < 24 || !bytes.HasPrefix(b, []byte(pngSignature)) || string(b[12:16]) != "IHDR" {
		return 0, 0, false
	}
	w = int(binary.BigEndian.Uint32(b[16:20]))
	h = int(binary.BigEndian.Uint32(b[20:24]))
	if !sizeOK(w, h) {
		return 0, 0, false
	}
	return w, h, true
}

// ------------------------------------------------------------------ ids

// IDs hands out image ids. The low byte of an id travels as the placeholder
// cells' 256-color foreground and the high byte as a third combining mark,
// so ids only use those two bytes. 256-color survives every color profile
// Bubble Tea might downsample to on a kitty-capable terminal; a 24-bit color
// id would be mangled by a downsample to 256 colors. The low byte stays in
// 16..255 because colors 0..15 may be rewritten as the basic SGR 30-37/90-97
// codes, which don't carry an id.
type IDs struct{ n uint32 }

const idsPerHigh = 256 - 16

// Next returns a fresh id. Ids repeat only after 61440 of them, by which
// point the early ones are long gone.
func (a *IDs) Next() uint32 {
	n := a.n % (idsPerHigh * 256)
	a.n++
	return (n/idsPerHigh)<<24 | (16 + n%idsPerHigh)
}

// ------------------------------------------------------------------ escapes

// chunkSize is the most base64 the protocol allows in one escape sequence
// (a multiple of 4, as every chunk but the last must be).
const chunkSize = 4096

// Transmit is the escape sequence that sends enc to the terminal as image id
// and makes a virtual placement cols×rows cells big, ready for Rows to draw.
// q=2 keeps the terminal from answering, so no reply arrives as input.
// Sending it again with the same id replaces the picture.
func Transmit(id uint32, enc Encoded, cols, rows int) string {
	var sb strings.Builder
	data := enc.Base64
	first := true
	for first || len(data) > 0 {
		n := min(len(data), chunkSize)
		chunk := data[:n]
		data = data[n:]
		more := 0
		if len(data) > 0 {
			more = 1
		}
		sb.WriteString("\x1b_G")
		if first {
			fmt.Fprintf(&sb, "a=T,U=1,f=100,t=d,i=%d,p=1,c=%d,r=%d,q=2,", id, cols, rows)
			first = false
		} else {
			// Later chunks may carry only m (and q).
			sb.WriteString("q=2,")
		}
		sb.WriteString("m=")
		sb.WriteString(strconv.Itoa(more))
		sb.WriteByte(';')
		sb.WriteString(chunk)
		sb.WriteString("\x1b\\")
	}
	return sb.String()
}

// Place is the escape sequence that resizes image id's virtual placement to
// cols×rows cells (it replaces the placement Transmit made, which has the
// same placement id). Use it when the pane width changes.
func Place(id uint32, cols, rows int) string {
	return PlaceAt(id, 1, cols, rows)
}

// PlaceAt is the escape sequence that makes (or resizes) image id's virtual
// placement number placement, cols×rows cells. An image can have several,
// one per size it's drawn at; PlacementRows draws the cells for one.
func PlaceAt(id, placement uint32, cols, rows int) string {
	return fmt.Sprintf("\x1b_Ga=p,U=1,i=%d,p=%d,c=%d,r=%d,q=2\x1b\\", id, placement, cols, rows)
}

// Delete is the escape sequence that deletes the given images and frees
// their data in the terminal (d=I; a lowercase i would keep the data).
func Delete(ids ...uint32) string {
	var sb strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&sb, "\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", id)
	}
	return sb.String()
}

// ------------------------------------------------------------------ placeholders

// Placeholder is the character whose cells the terminal paints images over.
const Placeholder = '\U0010EEEE'

// MaxCells is the most rows (or columns) a placeholder grid can number: one
// per combining mark in the table.
const MaxCells = len(diacritics)

// Rows draws image id as rows lines of cols placeholder cells each. Every
// cell names its own row and column, so any slice of the lines (for
// scrolling) still shows the right part of the picture. cols and rows are
// clamped to MaxCells.
func Rows(id uint32, cols, rows int) []string {
	return PlacementRows(id, 0, cols, rows)
}

// MaxPlacement is the highest placement id PlacementRows can name: it
// travels as a 256-color underline color, like the image id's low byte.
const MaxPlacement = 255

// PlacementRows is Rows for one of the image's placements (see PlaceAt),
// named by the cells' underline color. Placement 0 names none, and the
// terminal picks any of the image's placements; use a number when the
// image is drawn at more than one size. Above MaxPlacement counts as 0.
func PlacementRows(id, placement uint32, cols, rows int) []string {
	cols = max(0, min(cols, MaxCells))
	rows = max(0, min(rows, MaxCells))
	start := "\x1b[38;5;" + strconv.Itoa(int(id&0xff)) + "m"
	end := "\x1b[39m"
	if placement > 0 && placement <= MaxPlacement {
		start += "\x1b[58;5;" + strconv.Itoa(int(placement)) + "m"
		end += "\x1b[59m"
	}
	var high string
	if h := id >> 24; h != 0 {
		high = string(diacritics[h])
	}

	out := make([]string, rows)
	var sb strings.Builder
	for r := range rows {
		sb.Reset()
		sb.WriteString(start)
		for c := range cols {
			sb.WriteRune(Placeholder)
			sb.WriteRune(diacritics[r])
			sb.WriteRune(diacritics[c])
			sb.WriteString(high)
		}
		sb.WriteString(end)
		out[r] = sb.String()
	}
	return out
}

// ------------------------------------------------------------------ fitting

// CellSize is the size of one terminal cell in pixels.
type CellSize struct{ Width, Height int }

// DefaultCellSize is a common cell size, for when the terminal won't say.
var DefaultCellSize = CellSize{Width: 8, Height: 16}

// Fit returns the cell grid for a w×h pixel image at most maxCols wide.
// Images are shown at their natural size, shrunk to fit the width (never
// enlarged, which only blurs them), with the aspect ratio kept. The grid is
// also capped at MaxCells rows and columns, the most the placeholders can
// number. Returns zeros when nothing can be shown.
func Fit(w, h, maxCols int, cell CellSize) (cols, rows int) {
	if w <= 0 || h <= 0 || maxCols <= 0 {
		return 0, 0
	}
	if cell.Width <= 0 || cell.Height <= 0 {
		cell = DefaultCellSize
	}
	maxCols = min(maxCols, MaxCells)
	cols = min(maxCols, ceilDiv(w, cell.Width))
	rows = rowsFor(w, h, cols, cell)
	if rows > MaxCells {
		rows = MaxCells
		// The width the image has at MaxCells rows tall.
		cols = max(1, min(maxCols, ceilDiv(w*rows*cell.Height, h*cell.Width)))
		rows = min(MaxCells, rowsFor(w, h, cols, cell))
	}
	return cols, rows
}

// rowsFor is how many rows a w×h image takes when scaled to cols columns.
func rowsFor(w, h, cols int, cell CellSize) int {
	heightPx := h * cols * cell.Width / w
	return max(1, ceilDiv(heightPx, cell.Height))
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }
