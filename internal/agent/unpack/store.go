// Package unpack is the agent side of imports, module M6. It receives uploads,
// inspects them and turns them into the files of a new volume. See README.md.
package unpack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// reserve stays free on the disk, because log capture pauses below 2 GB.
	reserve = 2 << 30
	// forgotten uploads are deleted here even if the control plane never asks.
	keepUploads = 7 * 24 * time.Hour
)

// Error is a refusal with a code from the contract. Status is for HTTP answers.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func refuse(status int, code, format string, a ...any) *Error {
	return &Error{status, code, fmt.Sprintf(format, a...)}
}

type Config struct {
	StateDir  string // uploads are kept in here
	ImportDir string // where an Admin puts files by hand, never changed
	// VolumeFree returns the free bytes where the engine keeps its volumes.
	// By default, the free bytes at StateDir.
	VolumeFree func() (int64, error)
	// MaxUnpacked limits the unpacked size. By default 200 GiB.
	MaxUnpacked int64
}

// Store holds the uploads of this host. It implements the import part of the agent API.
type Store struct {
	Config
	dir     string
	ctx     context.Context
	stop    context.CancelFunc
	work    sync.WaitGroup
	slots   chan struct{} // inspections at a time
	mu      sync.Mutex
	uploads map[string]*upload
}

// upload is one archive or folder item. The fields that JSON shows are on disk.
type upload struct {
	ID         string      `json:"id"`
	Content    string      `json:"content"` // world, server or proxy
	Filename   string      `json:"filename,omitempty"`
	Size       int64       `json:"size,omitempty"`
	FolderItem string      `json:"folder_item,omitempty"`
	Inspection *Inspection `json:"inspection"`
	Plan       plan        `json:"plan"`
	Secret     string      `json:"secret,omitempty"`
	Failure    *failure    `json:"failure"`

	dir      string
	received int64
	users    int // readers and writers of the files, so nobody deletes them
	writing  bool
}

type failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func Open(c Config) (*Store, error) {
	if c.MaxUnpacked == 0 {
		c.MaxUnpacked = 200 << 30
	}
	s := &Store{Config: c, dir: filepath.Join(c.StateDir, "uploads"), slots: make(chan struct{}, 2), uploads: map[string]*upload{}}
	if s.VolumeFree == nil {
		s.VolumeFree = func() (int64, error) { return diskFree(c.StateDir) }
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	items, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	for _, it := range items {
		u, err := load(filepath.Join(s.dir, it.Name()))
		if err != nil {
			slog.Warn("an unreadable upload is deleted", "upload", it.Name(), "error", err)
			os.RemoveAll(filepath.Join(s.dir, it.Name()))
			continue
		}
		s.uploads[u.ID] = u
		if u.state() == "inspecting" {
			s.startInspection(u)
		}
	}
	s.work.Go(s.sweep)
	return s, nil
}

// Close stops inspections. They start again with the next Open.
func (s *Store) Close() {
	s.stop()
	s.work.Wait()
}

func load(dir string) (*upload, error) {
	b, err := os.ReadFile(filepath.Join(dir, "upload.json"))
	if err != nil {
		return nil, err
	}
	u := &upload{dir: dir}
	if err := json.Unmarshal(b, u); err != nil {
		return nil, err
	}
	if u.ID != filepath.Base(dir) {
		return nil, errors.New("wrong id")
	}
	if u.FolderItem == "" && u.Failure == nil {
		// The file itself says how much arrived, so a crash loses nothing.
		st, err := os.Stat(u.data())
		if err != nil {
			return nil, err
		}
		u.received = min(st.Size(), u.Size)
	}
	return u, nil
}

func (u *upload) data() string { return filepath.Join(u.dir, "data") }

func (u *upload) save() error {
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	tmp := filepath.Join(u.dir, "upload.json.new")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(u.dir, "upload.json"))
}

func (u *upload) state() string {
	switch {
	case u.Failure != nil:
		return "rejected"
	case u.Inspection != nil:
		return "ready"
	case u.FolderItem == "" && u.received < u.Size:
		return "uploading"
	}
	return "inspecting"
}

func diskFree(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

type createRequest struct {
	Content    string  `json:"content"`
	Filename   *string `json:"filename"`
	Size       *int64  `json:"size_bytes"`
	FolderItem *string `json:"folder_item"`
}

var filenameRE = regexp.MustCompile(`^[^/\x00-\x1f]{1,255}$`)

// create is safe to repeat with the same values.
func (s *Store) create(id string, in createRequest) (view, error) {
	u := &upload{ID: id, Content: in.Content, dir: filepath.Join(s.dir, id)}
	switch {
	case !idRE.MatchString(id) || (in.Content != "world" && in.Content != "server" && in.Content != "proxy"):
		return view{}, refuse(400, "invalid_request", "Unknown kind of content")
	case in.FolderItem != nil && in.Filename == nil && in.Size == nil:
		if u.FolderItem = *in.FolderItem; !filenameRE.MatchString(u.FolderItem) || u.FolderItem == "." || u.FolderItem == ".." {
			return view{}, refuse(400, "invalid_request", "That is not a name in the import folder")
		}
	case in.FolderItem == nil && in.Filename != nil && in.Size != nil && *in.Size > 0:
		if u.Filename, u.Size = *in.Filename, *in.Size; !isArchive(u.Filename) {
			return view{}, refuse(400, "invalid_request", "The file must be a .zip, .tar.gz or .mcworld")
		}
	default:
		return view{}, refuse(400, "invalid_request", "Give filename and size_bytes, or folder_item")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.uploads[id]; old != nil {
		if old.Content != u.Content || old.Filename != u.Filename || old.Size != u.Size || old.FolderItem != u.FolderItem {
			return view{}, refuse(409, "operation_mismatch", "This upload exists with other values")
		}
		return old.view(), nil
	}
	if u.FolderItem != "" {
		src, err := s.source(u)
		if err != nil {
			return view{}, err
		}
		src.Close()
	} else if free, err := diskFree(s.dir); err != nil {
		return view{}, err
	} else if u.Size > free-reserve {
		return view{}, refuse(507, "not_enough_disk", "The host needs %s of free disk space for the archive and has %s", bytes(u.Size+reserve), bytes(free))
	}
	if err := s.prepare(u); err != nil {
		os.RemoveAll(u.dir)
		return view{}, err
	}
	s.uploads[id] = u
	if u.FolderItem != "" {
		s.startInspection(u)
	}
	return u.view(), nil
}

func (s *Store) prepare(u *upload) error {
	if err := os.RemoveAll(u.dir); err != nil {
		return err
	}
	if err := os.Mkdir(u.dir, 0o700); err != nil {
		return err
	}
	if u.FolderItem == "" {
		f, err := os.OpenFile(u.data(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		// Take the space now, so that two uploads cannot both count on it. The
		// flag 1 keeps the file's length, which says how much has arrived.
		err = syscall.Fallocate(int(f.Fd()), 1, 0, u.Size)
		if errors.Is(err, syscall.ENOSPC) {
			return refuse(507, "not_enough_disk", "The host does not have enough free disk space for the archive")
		}
		if err != nil && !errors.Is(err, syscall.EOPNOTSUPP) && !errors.Is(err, syscall.ENOSYS) {
			return err
		}
	}
	return u.save()
}

func isArchive(name string) bool {
	return isZip(name) || strings.HasSuffix(name, ".tar.gz")
}

// isZip also accepts .mcworld, the file that Bedrock exports a world to.
func isZip(name string) bool {
	return strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".mcworld")
}

func bytes(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }

func unknown() *Error { return refuse(404, "not_found", "Unknown upload") }

// use marks the files of an upload as in use until release is called.
func (s *Store) use(id string) (u *upload, release func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u = s.uploads[id]; u == nil {
		return nil, nil, unknown()
	}
	u.users++
	return u, func() {
		s.mu.Lock()
		u.users--
		s.mu.Unlock()
	}, nil
}

// append stores the next bytes. What arrived before a broken connection is
// kept, so the sender can continue from the new offset.
func (s *Store) append(id string, offset, length int64, body io.Reader) (int64, error) {
	u, release, err := s.use(id)
	if err != nil {
		return 0, err
	}
	defer release()
	s.mu.Lock()
	switch {
	case u.FolderItem != "":
		err = refuse(400, "invalid_request", "This import reads the import folder")
	case u.writing:
		err = refuse(409, "operation_running", "Another part of this upload is still arriving")
	case offset != u.received || u.Failure != nil:
		err = refuse(409, "offset_mismatch", "The upload is at %d", u.received)
	case length > u.Size-offset:
		err = refuse(413, "too_large", "More bytes than announced")
	default:
		u.writing = true
	}
	s.mu.Unlock()
	if err != nil {
		return 0, err
	}
	at := offset
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		u.writing = false
		if u.received = at; at == u.Size && at > offset {
			s.startInspection(u)
		}
	}()

	f, err := os.OpenFile(u.data(), os.O_WRONLY, 0)
	if err != nil {
		return offset, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return offset, err
	}
	n, err := io.Copy(f, io.LimitReader(body, u.Size-offset))
	if err == nil && offset+n == u.Size {
		if extra, _ := io.ReadFull(body, make([]byte, 1)); extra > 0 {
			// Nothing of this part can be trusted.
			return offset, errors.Join(refuse(413, "too_large", "More bytes than announced"), f.Truncate(offset))
		}
	}
	if serr := f.Sync(); serr != nil {
		return offset, errors.Join(serr, f.Truncate(offset))
	}
	at = offset + n
	if disk := (*fs.PathError)(nil); errors.Is(err, syscall.ENOSPC) {
		err = refuse(507, "not_enough_disk", "The host's disk is full")
	} else if err != nil && !errors.As(err, &disk) {
		err = refuse(400, "invalid_request", "The connection ended early. Continue at %d", at)
	}
	return at, err
}

// source opens the files of an upload.
func (s *Store) source(u *upload) (source, error) {
	if u.FolderItem == "" {
		f, err := os.Open(u.data())
		if err != nil {
			return nil, err
		}
		return s.archive(f, u.Filename)
	}
	missing := refuse(404, "not_found", "%q is not in the import folder", u.FolderItem)
	folder, err := os.OpenRoot(s.ImportDir)
	if err != nil {
		return nil, missing
	}
	defer folder.Close()
	st, err := folder.Lstat(u.FolderItem)
	switch {
	case errors.Is(err, fs.ErrPermission):
		return nil, damaged(err)
	case err != nil:
		return nil, missing
	case st.IsDir():
		root, err := folder.OpenRoot(u.FolderItem)
		if err != nil {
			return nil, damaged(err)
		}
		return &dirSource{root}, nil
	case !st.Mode().IsRegular() || !isArchive(u.FolderItem):
		return nil, missing
	}
	f, _, err := openRegular(folder, u.FolderItem)
	if err != nil {
		return nil, damaged(err)
	}
	return s.archive(f, u.FolderItem)
}

func (s *Store) archive(f *os.File, name string) (source, error) {
	if !isZip(name) {
		// Headers and padding of a .tar come on top of the files.
		return &tarSource{f, s.MaxUnpacked + s.MaxUnpacked/10 + 1<<30}, nil
	}
	z, err := openZip(f, maxDirectory)
	if err != nil {
		f.Close()
		return nil, err
	}
	return z, nil
}

func (s *Store) limits() (limits, error) {
	free, err := s.VolumeFree()
	if err != nil {
		return limits{}, err
	}
	if room := max(0, free-reserve); room < s.MaxUnpacked {
		return limits{room, refuse(507, "not_enough_disk", "The unpacked files need more disk space than the host has. %s are free, and %s must stay free", bytes(free), bytes(reserve))}, nil
	}
	return limits{s.MaxUnpacked, refuse(413, "too_large", "The unpacked files are larger than %s", bytes(s.MaxUnpacked))}, nil
}

// startInspection runs with s.mu held, or before the store is shared.
func (s *Store) startInspection(u *upload) {
	u.users++
	s.work.Go(func() {
		select {
		case s.slots <- struct{}{}:
			defer func() { <-s.slots }()
		case <-s.ctx.Done():
			return
		}
		f, err := s.inspect(u)
		if s.ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		u.users--
		if err != nil {
			e := (*Error)(nil)
			if !errors.As(err, &e) {
				slog.Error("an inspection failed", "upload", u.ID, "error", err)
				e = refuse(500, "internal", "The agent could not read the files: %v", err)
			}
			u.Failure = &failure{e.Code, e.Message}
			os.Remove(u.data())
		} else {
			u.Inspection, u.Plan, u.Secret = &f.inspection, f.plan, f.secret
		}
		if err := u.save(); err != nil {
			slog.Error("an inspection result is only in memory", "upload", u.ID, "error", err)
		}
	})
}

func (s *Store) inspect(u *upload) (f *finding, err error) {
	defer func() {
		// The archive is hostile input, so a mistake here must not stop the agent.
		if p := recover(); p != nil {
			slog.Error("an inspection crashed", "upload", u.ID, "panic", p)
			err = invalid("The archive cannot be read")
		}
	}()
	src, err := s.source(u)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	lim, err := s.limits()
	if err != nil {
		return nil, err
	}
	return inspect(s.ctx, src, u.Content, lim)
}

// Delete removes an upload. Deleting an unknown one is fine. The import folder
// itself is never changed.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.uploads[id]
	if u == nil {
		return nil
	}
	if u.users > 0 {
		return refuse(409, "operation_running", "The upload is still in use")
	}
	if err := os.RemoveAll(u.dir); err != nil {
		return err
	}
	delete(s.uploads, id)
	return nil
}

func (s *Store) sweep() {
	for {
		s.mu.Lock()
		var old []string
		for id, u := range s.uploads {
			last := time.Time{}
			for _, p := range []string{u.data(), filepath.Join(u.dir, "upload.json")} {
				if st, err := os.Stat(p); err == nil && st.ModTime().After(last) {
					last = st.ModTime()
				}
			}
			if time.Since(last) > keepUploads {
				old = append(old, id)
			}
		}
		s.mu.Unlock()
		for _, id := range old {
			if err := s.Delete(id); err == nil {
				slog.Info("deleted a forgotten upload", "upload", id)
			}
		}
		select {
		case <-time.After(time.Hour):
		case <-s.ctx.Done():
			return
		}
	}
}

// isLocked reports whether a running server holds its session.lock. Java locks
// the file, and the kernel shows that across containers.
func isLocked(body io.Reader) bool {
	x, ok := body.(*exact)
	if !ok {
		return false
	}
	f, ok := x.r.(*os.File)
	if !ok {
		return false
	}
	l := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: io.SeekStart, Start: 0, Len: math.MaxInt64}
	return syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &l) == nil && l.Type != syscall.F_UNLCK
}
