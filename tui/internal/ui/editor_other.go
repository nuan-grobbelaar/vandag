//go:build windows

package ui

import "os"

// Windows temp dirs are per-user already.
func ownedByMe(os.FileInfo) bool { return true }
