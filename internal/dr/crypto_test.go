package dr

import (
	"archive/tar"
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func testKey(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.key")
	id, err := GenerateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	key, err := LoadKey(path)
	if err != nil || KeyID(key) != id {
		t.Fatal("generated key does not load", err)
	}
	return key
}

func encrypt(t *testing.T, key, plain []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	if n, err := Encrypt(&out, bytes.NewReader(plain), key); err != nil || n != int64(len(plain)) {
		t.Fatal("encrypt", n, err)
	}
	return out.Bytes()
}

func TestEncryptRoundTripsEverySize(t *testing.T) {
	key := testKey(t)
	for _, size := range []int{0, 1, ChunkSize - 1, ChunkSize, ChunkSize + 1, 3*ChunkSize + 5} {
		plain := make([]byte, size)
		_, _ = rand.Read(plain)
		sealed := encrypt(t, key, plain)
		if bytes.Contains(sealed, plain[:min(size, 64)]) && size >= 16 {
			t.Fatalf("size %d: plaintext visible in the artefact", size)
		}
		got, err := DecryptBytes(sealed, key)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("size %d: round trip failed: %v", size, err)
		}
	}
}

// Negative controls: every modification of an artefact, and any other key, is refused.
func TestDecryptRefusesTamperingTruncationAndOtherKeys(t *testing.T) {
	key, other := testKey(t), testKey(t)
	plain := make([]byte, 2*ChunkSize+100)
	_, _ = rand.Read(plain)
	sealed := encrypt(t, key, plain)
	if _, err := DecryptBytes(sealed, other); !errors.Is(err, ErrWrongKey) {
		t.Fatal("another key was accepted", err)
	}
	chunk := 5 + ChunkSize + 16
	cases := map[string][]byte{
		"flipped byte":       func() []byte { b := bytes.Clone(sealed); b[headerSize+100] ^= 1; return b }(),
		"flipped salt":       func() []byte { b := bytes.Clone(sealed); b[20] ^= 1; return b }(),
		"final chunk gone":   sealed[:headerSize+2*chunk],
		"cut mid-chunk":      sealed[:headerSize+chunk+10],
		"trailing data":      append(bytes.Clone(sealed), 0),
		"bad magic":          append([]byte("XXXXXXXX"), sealed[8:]...),
		"chunks reordered":   append(append(append(bytes.Clone(sealed[:headerSize]), sealed[headerSize+chunk:headerSize+2*chunk]...), sealed[headerSize:headerSize+chunk]...), sealed[headerSize+2*chunk:]...),
		"final flag removed": func() []byte { b := bytes.Clone(sealed); b[headerSize+2*chunk+4] = 0; return b }(),
	}
	for name, b := range cases {
		if _, err := DecryptBytes(b, key); err == nil {
			t.Fatalf("%s: decrypted", name)
		}
	}
	// Two encryptions of the same input differ (random salt), so artefacts are not linkable.
	if bytes.Equal(encrypt(t, key, plain[:10]), encrypt(t, key, plain[:10])) {
		t.Fatal("encryption is deterministic")
	}
}

func TestKeyFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "k")
	if _, err := GenerateKey(path); err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateKey(path); !errors.Is(err, ErrKeyExists) {
		t.Fatal("a key file was overwritten", err)
	}
	for name, content := range map[string]string{"short": "abcd\n", "not hex": string(bytes.Repeat([]byte("z"), 64)), "empty": ""} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadKey(p); !errors.Is(err, ErrKeyFile) {
			t.Fatalf("%s key accepted", name)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadKey(path); !errors.Is(err, ErrKeyFile) {
			t.Fatal("a group/world-readable key was accepted")
		}
	}
}

func TestWALTarDecryptsShippedFilesOnly(t *testing.T) {
	key := testKey(t)
	dir := t.TempDir()
	files := map[string][]byte{"000000010000000000000003": bytes.Repeat([]byte{3}, 1000), "00000002.history": []byte("1\t0/3000000\tno recovery target\n")}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name+".enc"), encrypt(t, key, body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	n, err := WriteWALTar(&out, dir, key)
	if err != nil || n != 2 {
		t.Fatal("wal tar", n, err)
	}
	r := tar.NewReader(&out)
	for i := 0; i < 2; i++ {
		h, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(r)
		if !bytes.Equal(body, files[h.Name]) || h.Mode != 0o600 {
			t.Fatalf("%s restored wrongly", h.Name)
		}
	}
	// A tampered segment or an unexpected file name stops the stream.
	bad := filepath.Join(dir, "000000010000000000000003.enc")
	raw, _ := os.ReadFile(bad)
	raw[len(raw)-1] ^= 1
	_ = os.WriteFile(bad, raw, 0o600)
	if _, err = WriteWALTar(io.Discard, dir, key); err == nil {
		t.Fatal("a tampered segment was restored")
	}
	_ = os.WriteFile(bad, encrypt(t, key, []byte("x")), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "../evil.enc"), encrypt(t, key, []byte("x")), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "postgresql.conf.enc"), encrypt(t, key, []byte("x")), 0o600)
	if _, err = WriteWALTar(io.Discard, dir, key); err == nil {
		t.Fatal("a non-WAL file was restored")
	}
	for name, want := range map[string]bool{"000000010000000000000003": true, "00000002.history": true, "000000010000000000000002.00000028.backup": true,
		"000000010000000000000004.partial": true, "../000000010000000000000003": false, "000000010000000000000003.tmp": false, "pg_hba.conf": false} {
		if ValidWALName(name) != want {
			t.Fatalf("%s valid=%v", name, !want)
		}
	}
}
