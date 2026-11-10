//go:build !unix

package images

// CellSizeFromTTY can't ask the terminal on this platform; use
// RequestCellSize or DefaultCellSize instead.
func CellSizeFromTTY(fd uintptr) (CellSize, bool) {
	return CellSize{}, false
}
