package dr

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// walName accepts the file names PostgreSQL archives: segments (24 hex), timeline history
// files and backup history/partial files. Anything else in the shipped directory is refused.
var walName = regexp.MustCompile(`^[0-9A-F]{8}(\.history|[0-9A-F]{16}(\.[0-9A-F]{8}\.backup|\.partial)?)$`)

// ValidWALName reports whether name is an archivable PostgreSQL WAL file name.
func ValidWALName(name string) bool { return walName.MatchString(name) }

// WriteWALTar decrypts every shipped "<wal name>.enc" file of dir into one tar stream (names
// without ".enc", mode 0600), in name order, for restore_command to read. Each file is
// authenticated completely before its tar entry is written.
func WriteWALTar(w io.Writer, dir string, key []byte) (int, error) {
	names, err := filepath.Glob(filepath.Join(dir, "*.enc"))
	if err != nil {
		return 0, err
	}
	sort.Strings(names)
	tw := tar.NewWriter(w)
	count := 0
	for _, path := range names {
		name := strings.TrimSuffix(filepath.Base(path), ".enc")
		if !ValidWALName(name) {
			return count, errors.New("shipped WAL directory holds an unexpected file")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return count, err
		}
		plain, err := DecryptBytes(raw, key)
		if err != nil {
			return count, err
		}
		if err = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(plain)), ModTime: time.Unix(0, 0), Typeflag: tar.TypeReg}); err != nil {
			return count, err
		}
		if _, err = io.Copy(tw, bytes.NewReader(plain)); err != nil {
			return count, err
		}
		count++
	}
	return count, tw.Close()
}
