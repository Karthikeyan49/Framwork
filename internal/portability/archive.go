package portability

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"sort"
	"time"
)

// Archive limits. The compressed archive must fit the API's per-identity body budget once base64
// encoded (ADR077 "Performance envelope"); the expanded bytes are bounded separately, so a small
// archive cannot expand without limit (a decompression bomb is refused, never buffered).
const (
	MaxArchiveBytes  = 3 << 20
	MaxExpandedBytes = 16 << 20
	maxEntries       = 8
)

// Fixed entry names. Nothing else is read from an archive, so a name can never be a path that
// escapes anywhere: the archive is never extracted to a file system.
const (
	ManifestPath       = "manifest.json"
	SourcePath         = "source.json"
	IRPath             = "ir.json"
	DictionaryJSONPath = "dictionary.json"
	DictionaryMDPath   = "dictionary.md"
	ProvenancePath     = "provenance.json"
)

// entryLimits bounds each entry by name. The hashed entries are the manifest and the four files it
// lists; provenance.json is the only entry outside the hashed part.
var entryLimits = map[string]int64{
	ManifestPath:       1 << 20,
	SourcePath:         2 << 20,
	IRPath:             4 << 20,
	DictionaryJSONPath: 4 << 20,
	DictionaryMDPath:   4 << 20,
	ProvenancePath:     4 << 10,
}

var errArchive = errors.New("invalid bundle archive")
var errTooLarge = errors.New("bundle archive too large")

// writeArchive produces the deterministic archive: a ustar stream whose entries are the manifest
// first, then the listed files in path order, then the optional provenance; every header has the
// same fixed mode, owner and modification time (the Unix epoch), and the gzip header carries no
// name, no time and the "unknown" operating system. Identical entries give identical bytes with a
// given Go release; the bundle hash never depends on these bytes (it is the hash of the manifest).
func writeArchive(entries map[string][]byte) ([]byte, error) {
	names := make([]string, 0, len(entries))
	for name := range entries {
		if _, ok := entryLimits[name]; !ok {
			return nil, errArchive
		}
		if name != ManifestPath && name != ProvenancePath {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if _, ok := entries[ManifestPath]; !ok {
		return nil, errArchive
	}
	ordered := append([]string{ManifestPath}, names...)
	if _, ok := entries[ProvenancePath]; ok {
		ordered = append(ordered, ProvenancePath)
	}
	var out bytes.Buffer
	zw, err := gzip.NewWriterLevel(&out, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	zw.Header = gzip.Header{OS: 255}
	tw := tar.NewWriter(zw)
	for _, name := range ordered {
		body := entries[name]
		header := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(body)), ModTime: time.Unix(0, 0).UTC(), Format: tar.FormatUSTAR}
		if err = tw.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err = tw.Write(body); err != nil {
			return nil, err
		}
	}
	if err = tw.Close(); err != nil {
		return nil, err
	}
	if err = zw.Close(); err != nil {
		return nil, err
	}
	if out.Len() > MaxArchiveBytes {
		return nil, errTooLarge
	}
	return out.Bytes(), nil
}

// readArchive reads a gzip-compressed or plain ustar/PAX archive into memory. It accepts only
// regular files with one of the fixed names, each at most once and within its own limit, and at
// most MaxExpandedBytes in all. Links, directories, devices, unknown names, duplicates, a second
// gzip member and data after the gzip stream are refused.
func readArchive(raw []byte) (map[string][]byte, error) {
	if len(raw) == 0 {
		return nil, errArchive
	}
	if len(raw) > MaxArchiveBytes {
		return nil, errTooLarge
	}
	var stream io.Reader = bytes.NewReader(raw)
	var zr *gzip.Reader
	var compressed *bytes.Reader
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		var err error
		// bytes.Reader is an io.ByteReader, so gzip reads it without buffering ahead and the
		// bytes after the first member stay unread in it.
		compressed = bytes.NewReader(raw)
		zr, err = gzip.NewReader(compressed)
		if err != nil {
			return nil, errArchive
		}
		zr.Multistream(false)
		stream = zr
	}
	budget := &limitedReader{r: stream, n: MaxExpandedBytes}
	tr := tar.NewReader(budget)
	entries := map[string][]byte{}
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if budget.exceeded {
				return nil, errTooLarge
			}
			return nil, errArchive
		}
		limit, known := entryLimits[header.Name]
		if !known || (header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA) || header.Size < 0 || len(entries) >= maxEntries {
			return nil, errArchive
		}
		if _, duplicate := entries[header.Name]; duplicate {
			return nil, errArchive
		}
		if header.Size > limit {
			return nil, errTooLarge
		}
		body, err := io.ReadAll(io.LimitReader(tr, limit+1))
		if err != nil {
			if budget.exceeded {
				return nil, errTooLarge
			}
			return nil, errArchive
		}
		if int64(len(body)) != header.Size {
			return nil, errArchive
		}
		entries[header.Name] = body
	}
	if zr != nil {
		// The tar end marker was read; the gzip member must end here, with nothing after it.
		if _, err := io.Copy(io.Discard, budget); err != nil {
			if budget.exceeded {
				return nil, errTooLarge
			}
			return nil, errArchive
		}
		if budget.exceeded {
			return nil, errTooLarge
		}
		if zr.Close() != nil || compressed.Len() != 0 {
			return nil, errArchive
		}
	}
	return entries, nil
}

type limitedReader struct {
	r        io.Reader
	n        int64
	exceeded bool
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		// Probe one byte: the stream may end exactly at the limit.
		var one [1]byte
		k, err := l.r.Read(one[:])
		if k > 0 {
			l.exceeded = true
			return 0, errTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	k, err := l.r.Read(p)
	l.n -= int64(k)
	return k, err
}
