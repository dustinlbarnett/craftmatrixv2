package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"craftmatrix/internal/platform/httpapi"
)

// The browser gets the pictures of plugins from here, so the sites do not see
// who looks at them.
const (
	keepPictures = 30 * 24 * time.Hour
	maxPicture   = 2 << 20
	maxPictures  = 200 << 20 // bytes on the disk, checked every hour
)

// pictureTypes can be shown safely. An SVG could hold a script.
var pictureTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// withPictures sets the host that the site's pictures come from. They have a
// limit of their own, because that host is not the API, and a page of results
// has 20 of them.
func (w *web) withPictures(host string) *web {
	w.pictures = newWeb(w.name, w.agent, 20, 60, w.cache, host)
	return w
}

// picture returns where the console finds a picture, or "" if it is not one
// that getPluginPicture would fetch.
func (w *web) picture(address string) string {
	if len(address) > 500 || !w.pictures.trustedText(address) {
		return ""
	}
	return "/api/v1/plugin-pictures?" + url.Values{"address": {address}}.Encode()
}

func (s *Service) getPluginPicture(q *httpapi.Request) error {
	address := *q.Query("address")
	var from *web
	for _, name := range sourceNames {
		if w := s.source(name).site().pictures; from == nil && w.trustedText(address) {
			from = w
		}
	}
	if from == nil {
		return httpapi.Invalid("This is not the address of a plugin picture")
	}
	b, err := s.files.picture(q.Context(), from, address)
	if err != nil {
		return err
	}
	h := q.W.Header()
	h.Set("Content-Type", http.DetectContentType(b))
	h.Set("Content-Length", strconv.Itoa(len(b)))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if from.cache {
		h.Set("Cache-Control", "private, max-age=604800")
	}
	_, err = q.W.Write(b)
	return err
}

func (s *store) pictures() string { return filepath.Join(s.dir, "pictures") }

// picture reads a picture from the disk, or fetches and keeps it. Those of
// CurseForge are not kept, because its terms forbid that.
func (s *store) picture(ctx context.Context, w *web, address string) ([]byte, error) {
	sum := sha256.Sum256([]byte(address))
	path := filepath.Join(s.pictures(), hex.EncodeToString(sum[:]))
	if w.cache {
		if b, err := os.ReadFile(path); err == nil {
			return b, nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	res, err := w.send(ctx, http.MethodGet, address, "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxPicture+1))
	if err != nil {
		return nil, w.unavailable("stopped sending the picture")
	}
	if len(b) > maxPicture || !slices.Contains(pictureTypes, http.DetectContentType(b)) {
		return nil, httpapi.NotFound("picture that can be shown")
	}
	if w.cache {
		// Without room on the disk, the picture is still shown.
		if err := s.keepPicture(path, b); err != nil {
			slog.Warn("keeping a plugin picture", "error", err)
		}
	}
	return b, nil
}

func (s *store) keepPicture(path string, b []byte) error {
	f, err := os.CreateTemp(s.pictures(), "new-*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// cleanPictures deletes pictures from before a time, and then the oldest ones
// until the rest fits into the limit.
func (s *store) cleanPictures(before time.Time, limit int64) error {
	all, err := os.ReadDir(s.pictures())
	var files []fs.FileInfo
	for _, f := range all {
		if info, e := f.Info(); e == nil {
			files = append(files, info)
		}
	}
	slices.SortFunc(files, func(a, b fs.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	var size int64
	for _, f := range files {
		if size += f.Size(); size > limit || f.ModTime().Before(before) {
			err = errors.Join(err, os.Remove(filepath.Join(s.pictures(), f.Name())))
		}
	}
	return err
}
