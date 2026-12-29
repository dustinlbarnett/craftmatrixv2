package unpack

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// maxSmallDirectory is the largest file list of a .zip in the file manager. It
// is smaller than for an import, because a host can have only 1 GB of memory.
// A list of this size still has more than 100,000 files.
const maxSmallDirectory = 16 << 20

// ErrNoRoom means that the files in an archive need more space than allowed.
var ErrNoRoom = errors.New("the unpacked files need more disk space than there is")

// Zip is an untrusted .zip file from the file manager. Its methods return an
// *Error for an archive that is damaged or unsafe.
type Zip struct{ src *zipSource }

// ZipFile is one entry of a Zip. Its path is safe, relative and clean.
type ZipFile struct {
	Path     string
	Folder   bool
	Modified time.Time
}

// OpenZip reads the list of files. The caller closes f.
func OpenZip(f *os.File) (*Zip, error) {
	src, err := openZip(f, maxSmallDirectory)
	if err != nil {
		return nil, err
	}
	return &Zip{src}, nil
}

// Check goes through the list without unpacking anything. It refuses unsafe
// paths, links and files that need more than room bytes. If everything is in
// one folder at the top, it returns its name.
func (z *Zip) Check(room int64) (top string, err error) {
	all, _, err := z.walk(room, func(entry, io.Reader) error { return nil })
	if err != nil {
		return "", err
	}
	if len(all) == 0 {
		return "", invalid("The archive is empty")
	}
	for name, folder := range all {
		if strings.Contains(name, "/") {
			continue
		}
		if top != "" || !folder {
			return "", nil
		}
		top = name
	}
	return top, nil
}

// Each unpacks the files one after the other. A file never gives more bytes
// than the list says, and its checksum is compared at its end. The body is nil
// for a folder.
func (z *Zip) Each(room int64, visit func(f ZipFile, body io.Reader) error) error {
	_, _, err := z.walk(room, func(e entry, body io.Reader) error {
		return visit(ZipFile{e.name, e.dir, e.mod}, body)
	})
	return err
}

func (z *Zip) walk(room int64, visit func(entry, io.Reader) error) (names, int64, error) {
	full := &Error{Code: "not_enough_disk", Message: ErrNoRoom.Error()}
	seen, total, err := walk(context.Background(), z.src, limits{room, full}, false, visit)
	if err == error(full) {
		err = ErrNoRoom
	}
	return seen, total, err
}
