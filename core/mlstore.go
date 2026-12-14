// Shared model store: runtimes and model files, downloaded once
// and kept by checksum in one folder at the top of Stash's plugins folder
// (which holds each plugin source's folder), so plugins that need the same
// file share one copy. The folder layout and the lock rule are the whole
// contract; nothing runs as a service:
//
//	<plugins dir>/.ml-store/files/<sha256>/<name>       a plain file
//	<plugins dir>/.ml-store/runtime/<sha256>/<library>  members of an archive
//	<plugins dir>/.ml-store/locks/<sha256>.lock          held while downloading
//	<plugins dir>/.ml-store/users/<plugin>.json          what each plugin uses
//
// A finished entry holds a ".ok" file naming its sha256, written only after
// the download was checked against the pinned size and checksum. A lock
// older than mlLockStale is abandoned and may be taken over.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// mlFile is one pinned download: the first URL that works is used, and every
// copy must match sha256 and size.
type mlFile struct {
	name    string
	urls    []string
	sha256  string
	size    int64
	members map[string]string // archive member -> name in the entry; nil for a plain file
	all     bool              // keep every regular file of the archive (flat)
	library string            // for a runtime: the library file to load
	exec    bool              // a plain file that is a program: made executable
}

const mlLockStale = 2 * time.Minute

// mlStoreDir is the shared folder at the top of Stash's plugins folder
// (pluginsPath). When Stash does not say, or the plugin is not under it, the
// folder beside the plugin is used.
func mlStoreDir(pluginDir, pluginsPath string) string {
	pluginDir = filepath.Clean(pluginDir)
	if pluginsPath != "" {
		root := filepath.Clean(pluginsPath)
		if rel, err := filepath.Rel(root, pluginDir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return filepath.Join(root, ".ml-store")
		}
	}
	return filepath.Join(filepath.Dir(pluginDir), ".ml-store")
}

const pluginsPathQuery = `query CuratorPluginsPath { configuration { general { pluginsPath } } }`

// stashPluginsPath asks Stash for its plugins folder ("" when it cannot say).
func stashPluginsPath(base string, headers map[string]string) string {
	data, err := graphqlQuery(base, headers, pluginsPathQuery, jvNull())
	if err != nil {
		return ""
	}
	return data.get("configuration").get("general").get("pluginsPath").asString()
}

// mlEntryDir is where a file's checked copy lives.
func mlEntryDir(store string, f mlFile) string {
	kind := "files"
	if f.members != nil || f.all {
		kind = "runtime"
	}
	return filepath.Join(store, kind, f.sha256)
}

// mlTarget is the path a caller uses: the plain file, or the runtime library.
func mlTarget(store string, f mlFile) string {
	if f.members != nil || f.all {
		return filepath.Join(mlEntryDir(store, f), f.library)
	}
	return filepath.Join(mlEntryDir(store, f), f.name)
}

// mlReady reports whether a checked copy is in place.
func mlReady(store string, f mlFile) bool {
	marker, err := os.ReadFile(filepath.Join(mlEntryDir(store, f), ".ok"))
	if err != nil || strings.TrimSpace(string(marker)) != f.sha256 {
		return false
	}
	_, err = os.Stat(mlTarget(store, f))
	return err == nil
}

// mlNote records that plugin uses these files, so an unused copy can be told
// apart from one another plugin still needs.
func mlNote(store, plugin string, files ...mlFile) error {
	users := filepath.Join(store, "users")
	if err := os.MkdirAll(users, 0o755); err != nil {
		return err
	}
	sums := make([]string, 0, len(files))
	for _, f := range files {
		sums = append(sums, f.sha256)
	}
	sort.Strings(sums)
	raw, _ := json.Marshal(map[string]any{"files": sums, "updated_at_ms": nowMs()})
	return writeFileAtomic(filepath.Join(users, plugin+".json"), raw)
}

func writeFileAtomic(path string, data []byte) error {
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// errMLBusy means another process holds the file's download lock.
var errMLBusy = errors.New("another plugin is downloading this file")

// mlEnsure makes a checked copy of f available and returns the path to use.
// progress, when set, receives bytes received so far.
func mlEnsure(store string, f mlFile, progress func(received int64)) (string, error) {
	if mlReady(store, f) {
		return mlTarget(store, f), nil
	}
	locks := filepath.Join(store, "locks")
	if err := os.MkdirAll(locks, 0o755); err != nil {
		return "", err
	}
	lock := filepath.Join(locks, f.sha256+".lock")
	release, err := mlLock(lock)
	if err != nil {
		return "", err
	}
	defer release()
	if mlReady(store, f) { // finished by another process while we waited
		return mlTarget(store, f), nil
	}
	var failures []string
	for _, url := range f.urls {
		fresh := func(received int64) {
			_ = os.Chtimes(lock, time.Now(), time.Now()) // keep the lock fresh
			if progress != nil {
				progress(received)
			}
		}
		if f.members == nil && !f.all {
			// A plain file streams to disk: a model can be larger than the
			// memory to spare.
			if err := mlFetchFile(store, url, f, fresh); err != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", url, err))
				continue
			}
			return mlTarget(store, f), nil
		}
		data, err := mlFetch(url, f, fresh)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", url, err))
			continue
		}
		if err := mlInstall(store, f, data); err != nil {
			return "", err
		}
		return mlTarget(store, f), nil
	}
	return "", fmt.Errorf("could not download %s: %s", f.name, strings.Join(failures, "; "))
}

// mlLock takes the lock file, taking over one that went stale.
func mlLock(lock string) (func(), error) {
	for attempt := 0; attempt < 2; attempt++ {
		handle, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintf(handle, "%d\n", os.Getpid())
			handle.Close()
			return func() { _ = os.Remove(lock) }, nil
		}
		info, statErr := os.Stat(lock)
		if statErr == nil && time.Since(info.ModTime()) < mlLockStale {
			return nil, errMLBusy
		}
		_ = os.Remove(lock)
	}
	return nil, errMLBusy
}

// mlFetch downloads url into memory, checking size and checksum.
func mlFetch(url string, f mlFile, progress func(int64)) ([]byte, error) {
	client := &http.Client{Timeout: 30 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	hash := sha256.New()
	var buf bytes.Buffer
	chunk := make([]byte, 1<<20)
	for {
		n, err := resp.Body.Read(chunk)
		if n > 0 {
			buf.Write(chunk[:n])
			hash.Write(chunk[:n])
			if int64(buf.Len()) > f.size {
				return nil, fmt.Errorf("larger than the pinned %d bytes", f.size)
			}
			if progress != nil {
				progress(int64(buf.Len()))
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if int64(buf.Len()) != f.size {
		return nil, fmt.Errorf("got %d bytes, pinned %d", buf.Len(), f.size)
	}
	if sum := hex.EncodeToString(hash.Sum(nil)); sum != f.sha256 {
		return nil, fmt.Errorf("checksum %s does not match the pinned one", sum)
	}
	return buf.Bytes(), nil
}

// mlFetchFile downloads a plain file straight into a temporary entry folder,
// checking size and checksum as it goes, and renames the folder into place.
func mlFetchFile(store, url string, f mlFile, progress func(int64)) error {
	dir := mlEntryDir(store, f)
	tmp := fmt.Sprintf("%s.%d.tmp", dir, os.Getpid())
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()
	resp, err := (&http.Client{}).Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	mode := os.FileMode(0o644)
	if f.exec {
		mode = 0o755
	}
	out, err := os.OpenFile(filepath.Join(tmp, f.name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	hash := sha256.New()
	var received int64
	chunk := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(chunk)
		if n > 0 {
			received += int64(n)
			if received > f.size {
				out.Close()
				return fmt.Errorf("larger than the pinned %d bytes", f.size)
			}
			hash.Write(chunk[:n])
			if _, err := out.Write(chunk[:n]); err != nil {
				out.Close()
				return err
			}
			if progress != nil {
				progress(received)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	if received != f.size {
		return fmt.Errorf("got %d bytes, pinned %d", received, f.size)
	}
	if sum := hex.EncodeToString(hash.Sum(nil)); sum != f.sha256 {
		return fmt.Errorf("checksum %s does not match the pinned one", sum)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".ok"), []byte(f.sha256+"\n"), 0o644); err != nil {
		return err
	}
	_ = os.RemoveAll(dir)
	if err := os.Rename(tmp, dir); err != nil {
		return err
	}
	ok = true
	return nil
}

// mlInstall writes a checked download into its entry folder: through a
// temporary folder renamed into place, so a reader never sees half of it.
func mlInstall(store string, f mlFile, data []byte) error {
	dir := mlEntryDir(store, f)
	tmp := fmt.Sprintf("%s.%d.tmp", dir, os.Getpid())
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	var err error
	switch {
	case f.members == nil && !f.all:
		err = os.WriteFile(filepath.Join(tmp, f.name), data, 0o644)
	case strings.HasSuffix(f.name, ".zip"):
		err = mlUnzip(data, tmp, f)
	default:
		err = mlUntar(data, tmp, f)
	}
	if err == nil {
		if _, statErr := os.Stat(filepath.Join(tmp, f.library)); f.library != "" && statErr != nil {
			err = fmt.Errorf("%s has no %s", f.name, f.library)
		}
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(tmp, ".ok"), []byte(f.sha256+"\n"), 0o644)
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	_ = os.RemoveAll(dir)
	return os.Rename(tmp, dir)
}

// mlMemberName maps an archive member to its name in the entry ("" = skip).
func mlMemberName(f mlFile, member string) string {
	member = strings.TrimPrefix(path.Clean("/"+member), "/")
	if f.all {
		return path.Base(member)
	}
	return f.members[member]
}

func mlUntar(data []byte, dir string, f mlFile) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		// A flat archive keeps its symlinks to files beside them (macOS
		// programs load libfoo.1.dylib through one); any other link is skipped.
		if header.Typeflag == tar.TypeSymlink && f.all && !strings.ContainsAny(header.Linkname, `/\`) && header.Linkname != ".." {
			if name := mlMemberName(f, header.Name); name != "" && name != header.Linkname {
				if err := os.Symlink(header.Linkname, filepath.Join(dir, name)); err != nil {
					return err
				}
			}
			continue
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if name := mlMemberName(f, header.Name); name != "" {
			if err := mlWriteMember(filepath.Join(dir, name), reader); err != nil {
				return err
			}
		}
	}
}

func mlUnzip(data []byte, dir string, f mlFile) error {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	for _, file := range archive.File {
		if file.FileInfo().IsDir() {
			continue
		}
		name := mlMemberName(f, file.Name)
		if name == "" {
			continue
		}
		source, err := file.Open()
		if err != nil {
			return err
		}
		err = mlWriteMember(filepath.Join(dir, name), source)
		source.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func mlWriteMember(target string, source io.Reader) error {
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, source); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
