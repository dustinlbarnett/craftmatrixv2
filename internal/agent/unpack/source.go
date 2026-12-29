package unpack

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Limits on what an archive may contain. Real servers stay far below them.
const (
	maxEntries   = 500_000   // files and directories, also the implied ones
	maxNameBytes = 64 << 20  // all paths together
	maxPath      = 1024      // one path
	maxDepth     = 64        // directories inside each other
	maxDirectory = 100 << 20 // the file list of a .zip, which is read into memory
)

// limits is how much one read of an archive may produce.
type limits struct {
	bytes int64
	// over is the answer when the archive holds more.
	over *Error
}

type entry struct {
	name string // cleaned, relative, separated by /
	dir  bool
	size int64
	mod  time.Time
}

// source is an untrusted archive, or a directory in the import folder.
type source interface {
	// each calls f for every entry. The names are not checked yet.
	// The body must be read before f returns.
	each(ctx context.Context, f func(e entry, open func() (io.ReadCloser, error)) error) error
	Close() error
}

// names records every path of a source, true for a directory.
type names map[string]bool

// walk reads a source and calls visit for each entry that is safe to unpack.
// The first unsafe or damaged entry ends it with an *Error. With verify, it
// reads every file to the end, so that a damaged archive is found early.
func walk(ctx context.Context, src source, lim limits, verify bool, visit func(e entry, body io.Reader) error) (names, int64, error) {
	seen, nameBytes, total := names{}, 0, int64(0)
	add := func(name string, dir bool) error {
		was, ok := seen[name]
		if ok && was && dir {
			return nil
		}
		if ok {
			return invalid("The archive contains %q twice", name)
		}
		if seen[name] = dir; len(seen) > maxEntries {
			return &Error{Code: "too_large", Message: fmt.Sprintf("The archive has more than %d files and directories", maxEntries)}
		}
		return nil
	}
	err := src.each(ctx, func(e entry, open func() (io.ReadCloser, error)) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, err := cleanName(e.name)
		if err != nil || name == "" {
			return err
		}
		if nameBytes += len(name); nameBytes > maxNameBytes {
			return &Error{Code: "too_large", Message: "The file names in the archive are too long"}
		}
		for i, c := range name {
			if c == '/' {
				if err := add(name[:i], true); err != nil {
					return err
				}
			}
		}
		if err := add(name, e.dir); err != nil {
			return err
		}
		e.name = name
		if e.dir {
			return visit(e, nil)
		}
		if e.size < 0 || e.size > lim.bytes-total {
			return lim.over
		}
		total += e.size
		body, err := open()
		if err != nil {
			return damaged(err)
		}
		defer body.Close()
		r := &exact{ctx: ctx, r: body, name: name, left: e.size}
		if err := visit(e, r); err != nil {
			return err
		}
		if verify {
			_, err = io.Copy(io.Discard, r)
		}
		return err
	})
	return seen, total, damaged(err)
}

// exact returns as many bytes as the archive announced, and fails if there are
// fewer or more. It also reaches the end of the body, where checksums are compared.
type exact struct {
	ctx  context.Context
	r    io.Reader
	name string
	left int64
	done bool
}

func (x *exact) Read(p []byte) (int, error) {
	if x.done {
		return 0, io.EOF
	}
	if err := x.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if x.left == 0 {
		var one [1]byte
		_, err := io.ReadFull(x.r, one[:])
		if err == nil {
			return 0, invalid("%q is larger than announced", x.name)
		}
		if err != io.EOF {
			return 0, damaged(fmt.Errorf("%q: %w", x.name, err))
		}
		x.done = true
		return 0, io.EOF
	}
	n, err := x.r.Read(p[:min(int64(len(p)), x.left)])
	x.left -= int64(n)
	if err == io.EOF {
		if err = nil; x.left > 0 {
			err = io.ErrUnexpectedEOF
		}
	}
	if err != nil {
		return n, damaged(fmt.Errorf("%q: %w", x.name, err))
	}
	return n, nil
}

var driveRE = regexp.MustCompile(`^[A-Za-z]:`)

// cleanName returns a safe relative path, or "" for an entry to leave out.
// Nothing is repaired: a path that points outside is refused.
func cleanName(raw string) (string, error) {
	// Some Windows programs write backslashes.
	s := strings.ReplaceAll(raw, `\`, "/")
	if strings.HasPrefix(s, "/") || driveRE.MatchString(s) {
		return "", invalid("The archive contains the unsafe path %q", short(raw))
	}
	s = strings.ToValidUTF8(s, "_") // old .zip files have names in unknown encodings
	var parts []string
	for p := range strings.SplitSeq(s, "/") {
		switch {
		case p == "" || p == ".":
			continue
		case p == "..":
			return "", invalid("The archive contains the unsafe path %q", short(raw))
		case len(p) > 255 || strings.ContainsFunc(p, func(c rune) bool { return c < 0x20 || c == 0x7f }):
			return "", invalid("The archive contains the unusable file name %q", short(raw))
		case p == "__MACOSX" || p == ".DS_Store" || p == "Thumbs.db":
			return "", nil
		}
		parts = append(parts, p)
	}
	if s = strings.Join(parts, "/"); len(s) > maxPath || len(parts) > maxDepth {
		return "", invalid("The archive contains the unusable file name %q", short(raw))
	}
	return s, nil
}

func short(s string) string {
	s = strings.ToValidUTF8(s, "_")
	if len(s) > 100 {
		s = strings.ToValidUTF8(s[:100], "") + "…"
	}
	return s
}

func link(name string) error {
	return invalid("%q is a link or a special file. Archives may contain only files and directories", short(name))
}

// ---------------------------------------------------------------- .tar.gz

type tarSource struct {
	f *os.File
	// max limits everything that comes out of gzip, also what is not a file.
	max int64
}

func (t *tarSource) Close() error { return t.f.Close() }

func (t *tarSource) each(ctx context.Context, f func(entry, func() (io.ReadCloser, error)) error) error {
	if _, err := t.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	gz, err := gzip.NewReader(t.f)
	if err != nil {
		return err
	}
	all := &capped{ctx: ctx, r: gz, left: t.max}
	tr := tar.NewReader(all)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			// The rest is padding. Reading it checks the gzip checksum.
			_, err = io.Copy(io.Discard, all)
			return err
		}
		if err != nil {
			return err
		}
		e := entry{name: h.Name, size: h.Size, mod: h.ModTime}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeGNUSparse:
		case tar.TypeDir:
			e.dir = true
		case tar.TypeXGlobalHeader:
			continue
		default:
			return link(h.Name)
		}
		if err := f(e, func() (io.ReadCloser, error) { return io.NopCloser(tr), nil }); err != nil {
			return err
		}
	}
}

type capped struct {
	ctx  context.Context
	r    io.Reader
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	if c.left -= int64(n); c.left < 0 {
		return 0, &Error{Code: "too_large", Message: "The archive unpacks to more than is allowed"}
	}
	return n, err
}

// ------------------------------------------------------------------- .zip

type zipSource struct {
	f *os.File
	z *zip.Reader
}

// budget stops the zip package from reading an endless file list into memory.
type budget struct {
	f    *os.File
	left int64 // negative means no limit
}

func (b *budget) ReadAt(p []byte, off int64) (int, error) {
	if b.left >= 0 {
		if int64(len(p)) > b.left {
			return 0, &Error{Code: "too_large", Message: "The archive has too many files"}
		}
		b.left -= int64(len(p))
	}
	return b.f.ReadAt(p, off)
}

func openZip(f *os.File, list int64) (*zipSource, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	b := &budget{f: f, left: list}
	z, err := zip.NewReader(b, st.Size())
	if err != nil {
		return nil, damaged(err)
	}
	b.left = -1
	return &zipSource{f, z}, nil
}

func (z *zipSource) Close() error { return z.f.Close() }

func (z *zipSource) each(_ context.Context, f func(entry, func() (io.ReadCloser, error)) error) error {
	for _, h := range z.z.File {
		e := entry{name: h.Name, size: int64(h.UncompressedSize64), mod: h.Modified}
		e.dir = strings.HasSuffix(h.Name, "/") || strings.HasSuffix(h.Name, `\`) || h.Mode().IsDir()
		if t := h.Mode().Type(); t != 0 && t != fs.ModeDir {
			return link(h.Name)
		}
		if h.Flags&1 != 0 {
			return invalid("The archive is protected with a password")
		}
		if err := f(e, h.Open); err != nil {
			return err
		}
	}
	return nil
}

// -------------------------------------------------------------- directory

// dirSource is a directory in the import folder. All access goes through
// os.Root, so that a link can never lead out of it, even if it changes meanwhile.
type dirSource struct{ root *os.Root }

func (d *dirSource) Close() error { return d.root.Close() }

func (d *dirSource) each(ctx context.Context, f func(entry, func() (io.ReadCloser, error)) error) error {
	return d.dir(ctx, ".", 0, f)
}

func (d *dirSource) dir(ctx context.Context, name string, depth int, f func(entry, func() (io.ReadCloser, error)) error) error {
	if depth > maxDepth {
		return invalid("%q has too many directories inside each other", short(name))
	}
	h, err := d.root.Open(name)
	if err != nil {
		return err
	}
	defer h.Close()
	for {
		items, err := h.ReadDir(1000)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		for _, it := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			p := path.Join(name, it.Name())
			if it.IsDir() {
				if err = f(entry{name: p, dir: true}, nil); err == nil {
					err = d.dir(ctx, p, depth+1, f)
				}
			} else {
				err = d.file(p, f)
			}
			if err != nil {
				return err
			}
		}
	}
}

func (d *dirSource) file(p string, f func(entry, func() (io.ReadCloser, error)) error) error {
	file, st, err := openRegular(d.root, p)
	if err != nil {
		return err
	}
	defer file.Close()
	return f(entry{name: p, size: st.Size(), mod: st.ModTime()}, func() (io.ReadCloser, error) { return file, nil })
}

// openRegular follows a link only to a regular file inside the root.
func openRegular(root *os.Root, name string) (*os.File, fs.FileInfo, error) {
	st, err := root.Stat(name)
	if err != nil {
		if l, lerr := root.Lstat(name); lerr == nil && l.Mode()&fs.ModeSymlink != 0 {
			return nil, nil, invalid("%q is a link that leads out of the directory or to nothing", short(name))
		}
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, nil, invalid("%q is a link to a directory, or a special file", short(name))
	}
	// Without O_NONBLOCK, a pipe that took the file's place would block here.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	if st, err = file.Stat(); err == nil && !st.Mode().IsRegular() {
		err = invalid("%q is not a regular file", short(name))
	}
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, st, nil
}

// damaged turns any reading problem into an *Error. A canceled context stays as it is.
func damaged(err error) error {
	if e := (*Error)(nil); err == nil || errors.As(err, &e) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	switch {
	case errors.Is(err, fs.ErrPermission):
		return invalid("The agent may not read everything: %v. Give its user read access", err)
	case errors.Is(err, zip.ErrAlgorithm):
		return invalid("The archive uses a compression that is not supported. Create it as a normal .zip or .tar.gz")
	case errors.Is(err, zip.ErrFormat), errors.Is(err, gzip.ErrHeader), errors.Is(err, tar.ErrHeader):
		return invalid("This is not a valid .zip or .tar.gz file")
	}
	return invalid("The files are damaged or incomplete: %v", err)
}

func invalid(format string, a ...any) *Error {
	return &Error{Code: "archive_invalid", Message: fmt.Sprintf(format, a...)}
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}
