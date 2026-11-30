// Package resume tells the terminal how to start mash again, so that a
// terminal which restarts can bring it back: the Program Resume Protocol,
// OSC 7577 (https://www.superlogical.com/rex/docs/build/program-resume).
//
// A report is one escape sequence written to the terminal. It carries no
// secret: the token only goes into the hash that signs it.
package resume

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// TokenEnv is the variable a terminal that can resume programs sets. Its
// value signs reports, so it must never be printed, and whatever mash
// starts should not inherit it.
const TokenEnv = "OSC7577_TOKEN"

// What every terminal has to accept. A terminal may take more, but one
// that doesn't would drop the report and keep an older one in its place.
const (
	maxArgs   = 64
	maxLength = 2048
)

// Command is what starts this program again: its name when PATH leads from
// that name to this program, else its full path, and then args. The name
// is preferred because it is what a terminal's trust rule is written for
// (Rex's `command = { "mash" }` matches the name and never a path). arg0
// is os.Args[0], executable is os.Executable and lookPath is exec.LookPath.
// It is nil when the program can't be named.
func Command(arg0 string, executable func() (string, error), lookPath func(string) (string, error), args ...string) []string {
	name := filepath.Base(arg0)
	program := name
	if name != arg0 {
		// Started by a path, so the name alone could start a different
		// mash, or none.
		path, err := executable()
		if err != nil {
			return nil
		}
		if found, err := lookPath(name); err != nil || !sameFile(found, path) {
			program = path
		}
	}
	return append([]string{program}, args...)
}

// sameFile is whether two paths lead to one file, through any links.
func sameFile(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	return err == nil && os.SameFile(ia, ib)
}

// Report is the sequence that tells the terminal to run argv to bring the
// process pid back. at is now: a terminal ignores a report that is more
// than a minute old. It is an error when the terminal would reject argv,
// and then nothing should be sent.
func Report(token string, pid int, at time.Time, argv []string) (string, error) {
	switch {
	case len(argv) == 0 || argv[0] == "":
		return "", errors.New("no program to run")
	case len(argv) > maxArgs:
		return "", fmt.Errorf("%d arguments, and a terminal has to take only %d", len(argv), maxArgs)
	case filepath.IsAbs(argv[0]):
	case filepath.Base(argv[0]) != argv[0]:
		return "", fmt.Errorf("%s is a relative path", argv[0])
	case strings.HasPrefix(argv[0], "-"):
		return "", fmt.Errorf("%s would be read as a flag", argv[0])
	}
	encoded := make([]string, len(argv))
	for i, arg := range argv {
		if !plainText(arg) {
			return "", fmt.Errorf("argument %d isn't plain text", i)
		}
		encoded[i] = base64.StdEncoding.EncodeToString([]byte(arg))
	}
	seq := sequence(token, fmt.Sprintf("pid=%d:time=%d:argv=%s", pid, at.Unix(), strings.Join(encoded, ",")))
	if len(seq) > maxLength {
		return "", fmt.Errorf("the report is %d bytes, and a terminal has to take only %d", len(seq), maxLength)
	}
	return seq, nil
}

// Clear is the sequence that tells the terminal to forget how to bring
// the process pid back. It is for when the user quits: a program that is
// killed, or loses its terminal, sends nothing, because that is when the
// terminal needs what it was told.
func Clear(token string, pid int, at time.Time) string {
	return sequence(token, fmt.Sprintf("pid=%d:time=%d:clear=1", pid, at.Unix()))
}

// sequence signs body and wraps it. The signature is a hash of the body
// and the token, which shows the sender knows the token without sending
// it.
func sequence(token, body string) string {
	mac := sha256.Sum256([]byte(body + ":" + token))
	return "\x1b]7577;" + body + ":mac=" + hex.EncodeToString(mac[:]) + "\x1b\\"
}

// plainText is whether s is UTF-8 with no control characters, which is
// all a report may carry.
func plainText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r >= 0x7f && r <= 0x9f {
			return false
		}
	}
	return true
}
