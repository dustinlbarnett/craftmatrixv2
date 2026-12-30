package plugins

import (
	"archive/zip"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"craftmatrix/internal/platform/httpapi"
)

// keepFiles is how long uploads can be installed.
const keepFiles = 24 * time.Hour

// store keeps files until they are sent to a host. Uploads, server packs and
// forwarding mods stay for a day, and so do modpacks from Modrinth. Every other download is
// deleted right after it was used.
type store struct{ dir string }

func openStore(dir string) (*store, error) {
	if dir == "" {
		return nil, errors.New("the plugin module needs a directory")
	}
	s := &store{dir}
	return s, errors.Join(os.MkdirAll(s.pictures(), 0o700), os.MkdirAll(s.packs(), 0o700))
}

func (s *store) upload(sha, name string) string { return filepath.Join(s.dir, "upload-"+sha+"-"+name) }
func (s *store) addon(sha string) string        { return filepath.Join(s.dir, "addon-"+sha) }
func (s *store) mod(sha string) string          { return filepath.Join(s.dir, "mod-"+sha) }
func (s *store) pack(source, version string) string {
	return filepath.Join(s.dir, "pack-"+source+"-"+version)
}

func (s *store) clean(before time.Time) error {
	all, err := os.ReadDir(s.dir)
	for _, f := range all {
		// The folders are what a stop left of an add-on that was being read.
		if info, e := f.Info(); e == nil && (info.Mode().IsRegular() || f.IsDir() && strings.HasPrefix(f.Name(), "addon-")) && info.ModTime().Before(before) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(s.dir, f.Name())))
		}
	}
	return err
}

// received is a complete file with a temporary name.
type received struct {
	path   string
	size   int64
	sha256 string
	hash   string // of the kind that was asked for
}

func (r received) drop() { os.Remove(r.path) }

func tooLarge(limit int64) error {
	most := fmt.Sprintf("%d MB", limit>>20)
	if limit >= 1<<30 && limit%(1<<30) == 0 {
		most = fmt.Sprintf("%d GB", limit>>30)
	}
	return httpapi.Fail(http.StatusRequestEntityTooLarge, "too_large", "The file is over "+most)
}

// receive stores a file of up to limit bytes.
func (s *store) receive(from io.Reader, extra hash.Hash, limit int64) (r received, err error) {
	f, err := os.CreateTemp(s.dir, "new-*")
	if err != nil {
		return r, err
	}
	r.path = f.Name()
	defer func() {
		f.Close()
		if err != nil {
			r.drop()
		}
	}()
	sum := sha256.New()
	to := io.MultiWriter(f, sum)
	if extra != nil {
		to = io.MultiWriter(f, sum, extra)
	}
	if r.size, err = io.Copy(to, io.LimitReader(from, limit+1)); err != nil {
		return r, err
	}
	if r.size > limit {
		return r, tooLarge(limit)
	}
	r.sha256 = hex.EncodeToString(sum.Sum(nil))
	if extra != nil {
		r.hash = hex.EncodeToString(extra.Sum(nil))
	}
	return r, f.Close()
}

var hashes = map[string]func() hash.Hash{"sha512": sha512.New, "sha256": sha256.New, "sha1": sha1.New, "md5": md5.New}

func mismatch(name, why string) error {
	return httpapi.Conflict("download_mismatch", name+" was not installed, because "+why)
}

// download fetches a file of up to limit bytes and compares it with what the source published.
func (s *store) download(ctx context.Context, w *web, key string, r release, limit int64) (received, error) {
	var none received
	if r.Hash == "" || hashes[r.HashKind] == nil {
		return none, mismatch(r.FileName, w.name+" publishes no checksum for it")
	}
	if r.Size > limit {
		return none, tooLarge(limit)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute+time.Duration(r.Size>>20)*time.Second) // worlds have up to 4 GB
	defer cancel()
	if !w.trustedText(r.URL) {
		return none, w.unavailable("gave an address for the file that is not its own")
	}
	res, err := w.send(ctx, http.MethodGet, r.URL, key, nil)
	if err != nil {
		return none, err
	}
	defer res.Body.Close()
	got, err := s.receive(res.Body, hashes[r.HashKind](), limit)
	var known *httpapi.Error
	var disk *os.PathError
	switch {
	case errors.As(err, &known), errors.As(err, &disk), ctx.Err() == context.Canceled:
		return none, err
	case err != nil:
		return none, w.unavailable("stopped sending the file")
	case r.Size > 0 && got.size != r.Size:
		err = mismatch(r.FileName, fmt.Sprintf("it has %d bytes instead of %d", got.size, r.Size))
	case !strings.EqualFold(got.hash, r.Hash):
		err = mismatch(r.FileName, "its content does not match the checksum that "+w.name+" publishes")
	}
	if err != nil {
		got.drop()
		return none, err
	}
	return got, nil
}

// uploaded is receive for the body of a request.
func (s *store) uploaded(body io.Reader, extra hash.Hash, limit int64) (received, error) {
	r, err := s.receive(body, extra, limit)
	var known *httpapi.Error
	var disk *os.PathError
	if err != nil && !errors.As(err, &known) && !errors.As(err, &disk) {
		err = httpapi.Invalid("The upload was interrupted")
	}
	return r, err
}

func (s *Service) uploadPluginFile(q *httpapi.Request) (any, error) {
	name := *q.Query("file_name") // matches the pattern in the contract
	r, err := s.files.uploaded(q.Body, nil, maxFile)
	if err != nil {
		return nil, err
	}
	defer r.drop()
	z, err := zip.OpenReader(r.path)
	if err != nil {
		return nil, httpapi.Invalid("This is not a .jar file")
	}
	z.Close()
	if err := os.Rename(r.path, s.files.upload(r.sha256, name)); err != nil {
		return nil, err
	}
	return obj{"project_id": name, "version_id": r.sha256, "size_bytes": r.size}, nil
}

// send stores a plugin or mod on a host.
func (s *Service) send(ctx context.Context, hostID, sha, path string) error {
	return s.sendTo(ctx, hostID, "/plugin-files/"+sha, path)
}

func (s *Service) sendTo(ctx context.Context, hostID, call, path string) error {
	c, err := s.Agents.Client(ctx, hostID)
	if err != nil {
		return hostError(err)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute+time.Duration(info.Size()>>20)*time.Second)
	defer cancel()
	res, err := c.Send(ctx, "PUT", call, f, http.Header{"Content-Type": {"application/octet-stream"}})
	if err != nil {
		return hostError(err)
	}
	return res.Body.Close()
}
