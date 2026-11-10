//go:build unix

package images

import "golang.org/x/sys/unix"

// CellSizeFromTTY reads the cell size from the terminal's window size
// (TIOCGWINSZ), which also carries the window's size in pixels. ok is false
// when the terminal leaves the pixel fields at zero, as many do.
func CellSizeFromTTY(fd uintptr) (CellSize, bool) {
	ws, err := unix.IoctlGetWinsize(int(fd), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 || ws.Row == 0 || ws.Xpixel == 0 || ws.Ypixel == 0 {
		return CellSize{}, false
	}
	return CellSize{Width: int(ws.Xpixel) / int(ws.Col), Height: int(ws.Ypixel) / int(ws.Row)}, true
}
