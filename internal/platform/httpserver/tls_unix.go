//go:build unix

package httpserver

import (
	"io/fs"
	"os"
	"syscall"
)

func openTLSFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

func tlsPrivateModeAllowed(mode fs.FileMode) bool { return mode.Perm()&0o077 == 0 }
