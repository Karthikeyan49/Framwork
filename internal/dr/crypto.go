// Package dr holds the pieces of the backup and restore drill (ADR073) that are testable
// without a database: authenticated streaming encryption of backup artefacts with an
// operator key file, the database fingerprint compared before and after a restore, and the
// machine-readable drill report.
package dr

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Encrypted stream format framework-dr-enc-v1:
//
//	header  = "FWDRENC1" (8) || key id (8) || salt (32)
//	chunk   = plaintext length (4, big endian, <= ChunkSize) || flags (1) || AES-256-GCM ciphertext+tag
//	file key = HKDF-SHA256(operator key, salt, "framework-dr-enc-v1")
//	nonce    = 0x00000000 || chunk index (8, big endian)
//	AAD      = header || chunk index (8) || flags
//
// Flag bit 0 marks the final chunk (it may be empty), so truncation, reordering, splicing
// between files and trailing data are all detected. A wrong key fails on the key id before
// any output.
const (
	magic      = "FWDRENC1"
	headerSize = 8 + 8 + 32
	ChunkSize  = 1 << 20
	finalFlag  = 1
	keyInfo    = "framework-dr-enc-v1"
	KeySize    = 32
)

var (
	ErrKeyFile   = errors.New("backup key file must hold 64 hex characters and be readable only by its owner")
	ErrWrongKey  = errors.New("backup artefact was encrypted with another key")
	ErrCorrupt   = errors.New("backup artefact is corrupt, truncated or not framework-dr-enc-v1")
	ErrKeyExists = errors.New("backup key file already exists")
)

// KeyID is a short public identifier of a key (never the key itself).
func KeyID(key []byte) string {
	sum := sha256.Sum256(append([]byte("framework-dr-key-id-v1:"), key...))
	return hex.EncodeToString(sum[:8])
}

// GenerateKey writes a new random key to path (mode 0600) and refuses to overwrite.
func GenerateKey(path string) (string, error) {
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return "", ErrKeyExists
	}
	if err != nil {
		return "", errors.New("backup key file cannot be created")
	}
	_, err = f.WriteString(hex.EncodeToString(key) + "\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", errors.New("backup key file cannot be written")
	}
	return KeyID(key), nil
}

// LoadKey reads a key file. On Unix the file must not be readable by group or others.
func LoadKey(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256 {
		return nil, ErrKeyFile
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, ErrKeyFile
	}
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, ErrKeyFile
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != KeySize {
		return nil, ErrKeyFile
	}
	return key, nil
}

func fileAEAD(key, salt []byte) (cipher.AEAD, error) {
	fileKey, err := hkdf.Key(sha256.New, key, salt, keyInfo, KeySize)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(fileKey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func chunkNonceAAD(header []byte, index uint64, flags byte) (nonce, aad []byte) {
	nonce = make([]byte, 12)
	binary.BigEndian.PutUint64(nonce[4:], index)
	aad = make([]byte, 0, len(header)+9)
	aad = append(aad, header...)
	aad = binary.BigEndian.AppendUint64(aad, index)
	return nonce, append(aad, flags)
}

// Encrypt streams r to w. It never writes plaintext.
func Encrypt(w io.Writer, r io.Reader, key []byte) (int64, error) {
	if len(key) != KeySize {
		return 0, ErrKeyFile
	}
	header := make([]byte, headerSize)
	copy(header, magic)
	id, _ := hex.DecodeString(KeyID(key))
	copy(header[8:16], id)
	if _, err := rand.Read(header[16:]); err != nil {
		return 0, err
	}
	aead, err := fileAEAD(key, header[16:])
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriterSize(w, 64*1024)
	if _, err = bw.Write(header); err != nil {
		return 0, err
	}
	var total int64
	buf := make([]byte, ChunkSize)
	next := make([]byte, ChunkSize)
	n, rerr := io.ReadFull(r, buf)
	for index := uint64(0); ; index++ {
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			return total, rerr
		}
		// Read ahead to know whether this chunk is the last one.
		var m int
		var nerr error
		final := rerr != nil
		if !final {
			m, nerr = io.ReadFull(r, next)
			final = m == 0 && (errors.Is(nerr, io.EOF) || errors.Is(nerr, io.ErrUnexpectedEOF))
			if nerr != nil && !errors.Is(nerr, io.EOF) && !errors.Is(nerr, io.ErrUnexpectedEOF) {
				return total, nerr
			}
		}
		var flags byte
		if final {
			flags = finalFlag
		}
		nonce, aad := chunkNonceAAD(header, index, flags)
		var prefix [5]byte
		binary.BigEndian.PutUint32(prefix[:4], uint32(n))
		prefix[4] = flags
		if _, err = bw.Write(prefix[:]); err != nil {
			return total, err
		}
		if _, err = bw.Write(aead.Seal(nil, nonce, buf[:n], aad)); err != nil {
			return total, err
		}
		total += int64(n)
		if final {
			return total, bw.Flush()
		}
		buf, next = next, buf
		n, rerr = m, nerr
	}
}

// Decrypt streams an encrypted artefact from r to w. Every chunk is authenticated before it
// is written; a stream that ends without its final chunk returns ErrCorrupt after the
// authentic prefix, so a consumer must treat a non-nil error as a failed restore.
func Decrypt(w io.Writer, r io.Reader, key []byte) (int64, error) {
	if len(key) != KeySize {
		return 0, ErrKeyFile
	}
	br := bufio.NewReaderSize(r, 64*1024)
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(br, header); err != nil || string(header[:8]) != magic {
		return 0, ErrCorrupt
	}
	if hex.EncodeToString(header[8:16]) != KeyID(key) {
		return 0, ErrWrongKey
	}
	aead, err := fileAEAD(key, header[16:])
	if err != nil {
		return 0, err
	}
	var total int64
	ct := make([]byte, ChunkSize+aead.Overhead())
	for index := uint64(0); ; index++ {
		var prefix [5]byte
		if _, err = io.ReadFull(br, prefix[:]); err != nil {
			return total, ErrCorrupt
		}
		n, flags := binary.BigEndian.Uint32(prefix[:4]), prefix[4]
		if n > ChunkSize || flags&^finalFlag != 0 {
			return total, ErrCorrupt
		}
		body := ct[:int(n)+aead.Overhead()]
		if _, err = io.ReadFull(br, body); err != nil {
			return total, ErrCorrupt
		}
		nonce, aad := chunkNonceAAD(header, index, flags)
		plain, err := aead.Open(body[:0], nonce, body, aad)
		if err != nil {
			return total, ErrCorrupt
		}
		if _, err = w.Write(plain); err != nil {
			return total, err
		}
		total += int64(len(plain))
		if flags&finalFlag != 0 {
			if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
				return total, ErrCorrupt
			}
			return total, nil
		}
	}
}

// DecryptBytes decrypts a whole artefact held in memory.
func DecryptBytes(raw, key []byte) ([]byte, error) {
	var out bytes.Buffer
	_, err := Decrypt(&out, bytes.NewReader(raw), key)
	return out.Bytes(), err
}
