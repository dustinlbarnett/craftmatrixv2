package volume

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Index says what is in a backup, so that a person can pick something from it
// without reading the whole archive.
type Index struct {
	Files []Entry `json:"files"`
	// Names are those of players, as far as the files of the server have them.
	Names []PlayerName `json:"names"`
	// Level is the folder of the main world of a Java server.
	Level string `json:"level_name"`
	bytes int
}

// Entry is a file, folder or link in a backup.
type Entry struct {
	Path     string    `json:"path"`
	Type     string    `json:"type"`
	Size     int64     `json:"size_bytes"`
	Modified time.Time `json:"modified_at"`
}

type PlayerName struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

// nameLists are the files of a server with names of players. usercache.json has
// everyone who was there in the last month.
var nameLists = []string{"usercache.json", "whitelist.json", "ops.json", "banned-players.json"}

// maxIndex limits an index to about 200,000 files. It travels as one answer.
const maxIndex = 20 << 20

var ErrTooMany = errors.New("the backup has too many files for a list")

// add notes one header of an archive. A name that no request can use is left out.
func (x *Index) add(h *tar.Header) error {
	if x.bytes += len(h.Name) + 50; x.bytes > maxIndex {
		return ErrTooMany
	}
	e := Entry{Path: path.Clean(h.Name), Modified: h.ModTime.UTC().Truncate(time.Second)}
	switch h.Typeflag {
	case tar.TypeDir:
		e.Type = "folder"
	case tar.TypeReg:
		e.Type, e.Size = "file", h.Size
	case tar.TypeSymlink:
		e.Type = "link"
	default:
		return nil
	}
	if Clean(e.Path) && strings.ToValidUTF8(e.Path, "") == e.Path {
		x.Files = append(x.Files, e)
	}
	return nil
}

const properties = "server.properties"

var levelName = regexp.MustCompile(`(?m)^\s*level-name\s*[=:][ \t]*(.*?)\s*$`)

// addTexts takes what the list needs from the files of the server.
func (x *Index) addTexts(texts map[string][]byte) {
	for _, name := range nameLists {
		x.addNames(texts[name])
	}
	x.Level = "world" // what the game does without a name
	if m := levelName.FindSubmatch(texts[properties]); m != nil && Clean(path.Clean(string(m[1]))) {
		x.Level = path.Clean(string(m[1]))
	}
}

// addNames reads one of the nameLists. The server writes them, so anything
// that does not fit is left out.
func (x *Index) addNames(text []byte) {
	var list []PlayerName
	if json.Unmarshal(text, &list) != nil {
		return
	}
	for _, p := range list {
		p.UUID = strings.ToLower(p.UUID)
		if p.UUID != "" && p.Name != "" && !slices.ContainsFunc(x.Names, func(q PlayerName) bool { return q.UUID == p.UUID }) {
			x.Names = append(x.Names, p)
		}
	}
}

// indexed is a tar.Writer that notes what it gets.
type indexed struct {
	*tar.Writer
	index *Index // nil once there is too much
}

func (t *indexed) WriteHeader(h *tar.Header) error {
	if t.index != nil && t.index.add(h) != nil {
		t.index = nil
	}
	return t.Writer.WriteHeader(h)
}

// ReadIndex makes the index of an archive, which takes as long as unpacking it.
func ReadIndex(in io.Reader) (*Index, error) {
	z, err := gzip.NewReader(bufio.NewReaderSize(in, 1<<20))
	if err != nil {
		return nil, err
	}
	x, texts := &Index{Files: []Entry{}, Names: []PlayerName{}}, map[string][]byte{}
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			x.addTexts(texts)
			return x, nil
		}
		if err != nil {
			return nil, err
		}
		if err := x.add(h); err != nil {
			return nil, err
		}
		if (h.Name == properties || slices.Contains(nameLists, h.Name)) && h.Typeflag == tar.TypeReg && h.Size <= MaxText {
			if texts[h.Name], err = io.ReadAll(t); err != nil {
				return nil, err
			}
		}
	}
}

// readTexts is addTexts with the files in use.
func (x *Index) readTexts(root *os.Root) error {
	texts := map[string][]byte{}
	for _, name := range append([]string{properties}, nameLists...) {
		f, err := read(root, name)
		if err != nil {
			return err
		}
		texts[name] = []byte(f.Text)
	}
	x.addTexts(texts)
	return nil
}
