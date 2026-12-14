package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// A flat tarball keeps the symlinks a macOS program loads its libraries
// through, but never one that points out of the folder.
func TestMLInstallFlatTarKeepsSiblingSymlinks(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	file := func(name, body string) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	link := func(name, target string) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Linkname: target, Typeflag: tar.TypeSymlink})
	}
	_ = tw.WriteHeader(&tar.Header{Name: "llama/", Typeflag: tar.TypeDir, Mode: 0o755})
	link("llama/libggml.1.dylib", "libggml.1.2.0.dylib") // before its target
	file("llama/libggml.1.2.0.dylib", "lib")
	file("llama/llama-server", "server")
	link("llama/escape", "../../etc/passwd")
	link("llama/abs", "/etc/passwd")
	_ = tw.Close()
	_ = gz.Close()
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	f := mlFile{name: "llama.tar.gz", sha256: hex.EncodeToString(sum[:]), size: int64(len(data)), all: true, library: "llama-server"}

	store := t.TempDir()
	if err := mlInstall(store, f, data); err != nil {
		t.Fatal(err)
	}
	if !mlReady(store, f) {
		t.Fatal("not ready after install")
	}
	dir := mlEntryDir(store, f)
	if body, err := os.ReadFile(filepath.Join(dir, "libggml.1.dylib")); err != nil || string(body) != "lib" {
		t.Fatalf("library link: %q %v", body, err)
	}
	for _, name := range []string{"escape", "abs"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s should be skipped, got %v", name, err)
		}
	}
	if got := mlTarget(store, f); got != filepath.Join(dir, "llama-server") {
		t.Fatalf("target %s", got)
	}
}
