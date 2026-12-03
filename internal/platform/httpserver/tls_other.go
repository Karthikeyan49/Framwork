//go:build !unix

package httpserver

import (
	"io/fs"
	"os"
)

func openTLSFile(path string) (*os.File, error) { return os.Open(path) }

// Windows access is governed by the deployment's NTFS ACLs.
func tlsPrivateModeAllowed(fs.FileMode) bool { return true }
