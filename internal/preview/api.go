// Package preview lays out the preview pane: a header pinned to the top
// (ID, title, and the fields that have a value, as icons), then two
// sections that scroll under it: the description rendered as Markdown with
// inline images, and the issue's activity (status changes and comments).
//
// Laying out and drawing are separate. Build makes
// the whole document once (it's pure, and the app caches it until the
// issue, width, activity or images change); Doc.View cuts out the rows
// for a scroll position, which is cheap enough to run every frame.
// Images are kitty Unicode-placeholder cells (see package images), so
// they're ordinary text: slicing rows clips them, and an overlay drawn on
// top simply replaces them.
package preview

import (
	"time"

	"github.com/delianides/linear-tui/internal/images"
	"github.com/delianides/linear-tui/internal/model"
)

type ImageState int

const (
	ImageLoading ImageState = iota
	ImageReady
	ImageFailed
)

// Image is what the app knows about one picture, by URL.
type Image struct {
	State ImageState
	// Set once ready: the id the picture was transmitted under, and its
	// size in pixels.
	ID             uint32
	PixelW, PixelH int
}

type ActivityState int

const (
	ActivityLoading ActivityState = iota
	ActivityFailed
	ActivityReady
)

// ActivityView is what we know about the issue's activity so far.
type ActivityView struct {
	State ActivityState
	// The failure, when State is ActivityFailed.
	Err      string
	Activity *model.Activity
}

type Input struct {
	Issue model.Issue
	// The content area, margins already taken off.
	Width, Height int
	// For the SLA countdown.
	Now time.Time
	// Pictures by URL. A URL that's missing hasn't been asked for yet; it
	// goes in Doc.Wanted.
	Images map[string]Image
	// The terminal draws kitty Unicode placeholders.
	Graphics bool
	// Pixels per cell, to size pictures.
	Cell     images.CellSize
	Activity ActivityView
	// The comment picked for a reaction or a reply (counting comments from
	// the top), highlighted; -1 for none.
	ReactTarget int
}

// CommentRows is where a comment landed, in Body rows.
type CommentRows struct{ Top, Height int }

// Placement is a size a ready picture is drawn at. A picture drawn at
// more than one size (in the description and, narrower, in a comment)
// gets a placement per size, numbered from 1 in the order they're drawn;
// the cells name theirs. The app sends images.PlaceAt when a placement's
// size differs from the one it last made.
type Placement struct {
	ID uint32
	// The placement's number, 1 to images.MaxPlacement.
	Placement  uint32
	Cols, Rows int
}

// Doc is the laid-out preview.
type Doc struct {
	// Input.Width: every row is exactly this many cells wide.
	Width int
	// Rows that don't scroll: the header, in its box. Each exactly Width
	// cells wide.
	Pinned []string
	// Rows that scroll under the header. Each exactly Width cells wide.
	Body []string
	// Each comment's position, top to bottom.
	Comments []CommentRows
	// Image URLs in the description that aren't in Input.Images yet.
	Wanted []string
	// Every ready picture that was drawn, with its size.
	Placements []Placement
}

// Build lays out the whole preview. Pure.
func Build(in Input) Doc {
	return build(in)
}

// ViewHeight is how many Body rows fit under the pinned header in a pane
// `height` rows tall.
func (d Doc) ViewHeight(height int) int {
	return max(0, height-len(d.Pinned))
}

// MaxScroll is the furthest Body can scroll in a pane `height` rows tall.
func (d Doc) MaxScroll(height int) int {
	return max(0, len(d.Body)-d.ViewHeight(height))
}

// View is the pane at a scroll position: exactly height rows of Width
// cells, the pinned header then the visible Body rows, with the " ↑ " and
// " ↓ more " markers when there's more above or below. scroll is clamped.
func (d Doc) View(scroll, height int) string {
	return d.view(scroll, height)
}
