//go:build !unix

package app

import "os/exec"

// ownGroup does nothing here: cancelling kills just the shell.
func ownGroup(*exec.Cmd) {}
