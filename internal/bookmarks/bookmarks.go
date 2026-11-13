// Package bookmarks is the issues you've bookmarked: a plain file of issue
// identifiers, one per line, newest first. It only lives on this machine;
// Linear knows nothing about it. Lines starting with # and blank lines are
// ignored, so the file can be edited by hand.
package bookmarks

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Header starts the file ltui writes.
const Header = "# ltui bookmarks: one issue id per line (b toggles one in ltui).\n"

// Parse reads the file's text: identifiers upper-cased, in order, each
// once.
func Parse(src string) []string {
	var ids []string
	for line := range strings.SplitSeq(src, "\n") {
		id := strings.ToUpper(strings.TrimSpace(line))
		if id == "" || strings.HasPrefix(id, "#") || slices.Contains(ids, id) {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// Load reads the file at path. No file means no bookmarks.
func Load(path string) ([]string, error) {
	src, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return Parse(string(src)), nil
}

// Save writes ids to path, making its directory if needed. It writes a
// temporary file and renames it over the old one, so the file is never
// left half written.
func Save(path string, ids []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(Header)
	for _, id := range ids {
		b.WriteString(id)
		b.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".bookmarks-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Toggle bookmarks id (at the top) or, if it's already bookmarked, drops
// it. added says which.
func Toggle(path, id string) (added bool, err error) {
	ids, err := Load(path)
	if err != nil {
		return false, err
	}
	id = strings.ToUpper(id)
	if i := slices.Index(ids, id); i >= 0 {
		return false, Save(path, slices.Delete(ids, i, i+1))
	}
	return true, Save(path, append([]string{id}, ids...))
}
