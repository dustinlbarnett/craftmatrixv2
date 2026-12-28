package volume

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
)

// packs reads what is needed to list the packs of a Bedrock world: the given
// files of the world, the given files of every folder in some folders, and the
// experiments that are on. What is missing is left out.
func packs(root *os.Root, in Request) (out Response, err error) {
	add := func(p string) error {
		if !Clean(p) {
			return nil
		}
		f, err := read(root, p)
		if err == nil && f.Problem == "" {
			out.Files = append(out.Files, f)
		}
		return err
	}
	for _, p := range in.Paths {
		if err := add(path.Join(in.Dir, p)); err != nil {
			return out, err
		}
	}
	for _, d := range in.Folders {
		dir := path.Join(in.Dir, d)
		list, err := entries(root, dir)
		if err != nil && !gone(err) {
			return out, err
		}
		for _, e := range list {
			if !e.IsDir() || len(out.Files) >= maxItems {
				continue
			}
			for _, n := range in.Names {
				if err := add(path.Join(dir, e.Name(), n)); err != nil {
					return out, err
				}
			}
		}
	}
	if in.File != "" {
		out.Names, err = experiments(root, path.Join(in.Dir, in.File), nil)
		if r := (*Refusal)(nil); errors.As(err, &r) {
			err = nil // no world yet
		}
	}
	return out, err
}

// experiments turns experiments of a Bedrock world on, and returns all that
// are on. The server must not run, because it writes the file when it stops.
func experiments(root *os.Root, p string, on []string) ([]string, error) {
	info, problem, err := find(root, p)
	if err != nil {
		return nil, err
	}
	if problem == "missing" {
		return nil, refuse("missing", "The server has no world yet")
	}
	if problem != "" || info.Size() > MaxText {
		return nil, fmt.Errorf("%s is not a file of a Bedrock world", p)
	}
	f, err := root.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxText))
	f.Close()
	if err != nil {
		return nil, err
	}
	after, names, err := setExperiments(b, on)
	if err != nil || slices.Equal(after, b) {
		return names, err
	}
	mode, uid, gid := owner(info)
	tmp := path.Join(path.Dir(p), ".craftmatrix-new")
	if err := root.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	w, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = w.Write(after)
	if err = errors.Join(err, w.Chown(uid, gid), w.Chmod(mode), w.Sync(), w.Close()); err == nil {
		err = root.Rename(tmp, p)
	}
	return names, err
}

var errLevel = errors.New("level.dat is not in the format of a Bedrock world")

// The types of a value in Minecraft's binary format that matter here.
const (
	tagEnd      = 0
	tagByte     = 1
	tagList     = 9
	tagCompound = 10
)

// levelHead is the version of the format and the size of the rest.
const levelHead = 8

// setExperiments edits a level.dat. Bedrock writes its numbers with the lowest
// byte first and does not compress the file. Everything else in the file stays
// exactly as it is, also what this version does not know.
func setExperiments(b []byte, on []string) (out []byte, names []string, err error) {
	if len(b) < levelHead+3 || int(binary.LittleEndian.Uint32(b[4:])) != len(b)-levelHead || b[levelHead] != tagCompound {
		return nil, nil, errLevel
	}
	n := nbt{b: b, at: levelHead + 1}
	n.text()
	from, to := 0, 0 // the content of the compound `experiments`, without its end
	rootEnd := 0
	n.entries(func(kind byte, name string) {
		if kind == tagCompound && name == "experiments" {
			from = n.at
			n.entries(func(kind byte, name string) {
				if kind == tagByte && n.at < len(b) && b[n.at] != 0 {
					names = append(names, name)
				}
				if slices.Contains(on, name) { // written again below
					n.bad = n.bad || kind != tagByte
				}
				n.skip(kind, 0)
			})
			to = n.at - 1
			return
		}
		n.skip(kind, 0)
	})
	rootEnd = n.at - 1
	if n.bad || n.at != len(b) {
		return nil, nil, errLevel
	}
	missing := slices.DeleteFunc(slices.Clone(on), func(s string) bool { return slices.Contains(names, s) })
	if len(missing) == 0 {
		return b, clean(names), nil
	}
	set := map[string]bool{}
	for _, m := range append(missing, "experiments_ever_used", "saved_with_toggled_experiments") {
		set[m] = true
	}
	var body []byte
	if to > 0 {
		// Keep what is not set here.
		k := nbt{b: b, at: from}
		k.entries(func(kind byte, name string) {
			begin := k.at - 3 - len(name)
			k.skip(kind, 0)
			if !set[name] {
				body = append(body, b[begin:k.at]...)
			}
		})
	}
	names = append(names, missing...)
	for _, m := range append(missing, "experiments_ever_used", "saved_with_toggled_experiments") {
		if set[m] {
			body = append(entry(body, tagByte, m), 1)
			delete(set, m)
		}
	}
	if to > 0 {
		out = slices.Concat(b[:from], body, b[to:])
	} else {
		out = entry(slices.Clone(b[:rootEnd]), tagCompound, "experiments")
		out = append(append(out, body...), tagEnd)
		out = append(out, b[rootEnd:]...)
	}
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-levelHead))
	return out, clean(names), nil
}

// clean leaves out the two notes that the game keeps next to the experiments.
func clean(names []string) []string {
	return slices.DeleteFunc(names, func(s string) bool {
		return s == "experiments_ever_used" || s == "saved_with_toggled_experiments"
	})
}

func entry(b []byte, kind byte, name string) []byte {
	b = binary.LittleEndian.AppendUint16(append(b, kind), uint16(len(name)))
	return append(b, name...)
}

// nbt walks through the format. After something that does not fit, bad is set
// and at is at the end.
type nbt struct {
	b   []byte
	at  int
	bad bool
}

func (n *nbt) move(by int) {
	if by < 0 || by > len(n.b)-n.at {
		n.bad, n.at = true, len(n.b)
		return
	}
	n.at += by
}

func (n *nbt) byte() byte {
	if n.at >= len(n.b) {
		n.bad = true
		return 0
	}
	n.at++
	return n.b[n.at-1]
}

func (n *nbt) int() int {
	at := n.at
	if n.move(4); n.bad {
		return 0
	}
	return int(int32(binary.LittleEndian.Uint32(n.b[at:])))
}

func (n *nbt) text() string {
	at := n.at
	if n.move(2); n.bad {
		return ""
	}
	size := int(binary.LittleEndian.Uint16(n.b[at:]))
	at = n.at
	if n.move(size); n.bad {
		return ""
	}
	return strings.Clone(string(n.b[at:n.at]))
}

// entries calls f at the value of each entry of a compound. f has to move
// behind it.
func (n *nbt) entries(f func(kind byte, name string)) {
	for !n.bad {
		kind := n.byte()
		if kind == tagEnd {
			return
		}
		name := n.text()
		if !n.bad {
			f(kind, name)
		}
	}
}

func (n *nbt) skip(kind byte, depth int) {
	if depth > 100 {
		n.bad = true
		return
	}
	switch kind {
	case tagByte:
		n.move(1)
	case 2: // short
		n.move(2)
	case 3, 5: // int, float
		n.move(4)
	case 4, 6: // long, double
		n.move(8)
	case 7, 11, 12: // arrays
		n.move(n.int() * map[byte]int{7: 1, 11: 4, 12: 8}[kind])
	case 8:
		n.text()
	case tagList:
		of, size := n.byte(), n.int()
		if of == tagEnd {
			return
		}
		for i := 0; i < size && !n.bad; i++ {
			n.skip(of, depth+1)
		}
	case tagCompound:
		n.entries(func(kind byte, _ string) { n.skip(kind, depth+1) })
	default:
		n.bad = true
	}
}
