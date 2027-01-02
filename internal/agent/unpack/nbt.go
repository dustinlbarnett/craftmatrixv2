package unpack

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"strconv"
	"strings"
)

var errNBT = errors.New("not a valid level.dat")

// nbt reads just enough of Minecraft's binary format to find one text value.
type nbt struct {
	r *bufio.Reader
	// little is set for Bedrock, which writes numbers with the lowest byte first.
	little bool
}

// The editions of the game, whose worlds have nothing in common.
const (
	java    = "java"
	bedrock = "bedrock"
)

// readLevel returns the edition of a level.dat with this size, and the version
// that last saved the world, or "" if the file does not say.
func readLevel(r io.Reader, size int64) (edition, version string, err error) {
	in := bufio.NewReader(r)
	// Bedrock begins with the version of the format and the size of the rest.
	head, _ := in.Peek(9)
	if len(head) < 9 || head[8] != 10 || int64(binary.LittleEndian.Uint32(head[4:])) != size-8 {
		version, err = levelVersion(in)
		return java, version, err
	}
	in.Discard(9)
	n := nbt{in, true}
	if _, err := n.text(); err != nil {
		return bedrock, "", err
	}
	version, err = n.lastOpened()
	return bedrock, version, err
}

// lastOpened looks for the version in the level.dat of a Bedrock world. It is a
// list, of which the game shows the first three numbers.
func (n nbt) lastOpened() (string, error) {
	for {
		t, err := n.r.ReadByte()
		if err != nil {
			return "", errNBT
		}
		if t == 0 {
			return "", nil
		}
		name, err := n.text()
		if err != nil {
			return "", err
		}
		if name != "lastOpenedWithVersion" || t != 9 {
			if err := n.skip(t, 0); err != nil {
				return "", err
			}
			continue
		}
		of, err := n.r.ReadByte()
		if err != nil {
			return "", errNBT
		}
		if count, err := n.number(4); err != nil || of != 3 || count < 3 {
			return "", errNBT
		}
		var parts []string
		for range 3 {
			v, err := n.number(4)
			if err != nil || v > 9999 {
				return "", errNBT
			}
			parts = append(parts, strconv.FormatInt(v, 10))
		}
		return strings.Join(parts, "."), nil
	}
}

// levelVersion returns the Minecraft version that last saved a world. It is ""
// for worlds from before 1.9, which do not record it.
func levelVersion(r io.Reader) (string, error) {
	in := bufio.NewReader(r)
	if magic, _ := in.Peek(2); string(magic) == "\x1f\x8b" {
		gz, err := gzip.NewReader(in)
		if err != nil {
			return "", err
		}
		in = bufio.NewReader(io.LimitReader(gz, 64<<20))
	}
	n := nbt{r: in}
	if t, err := in.ReadByte(); err != nil || t != 10 {
		return "", errNBT
	}
	if _, err := n.text(); err != nil {
		return "", err
	}
	s, err := n.find([]string{"Data", "Version", "Name"})
	if len(s) > 64 || !isASCII(s) || strings.ContainsFunc(s, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
		return "", errNBT
	}
	return s, err
}

func (n nbt) number(size int) (int64, error) {
	var b [8]byte
	if n.little {
		if _, err := io.ReadFull(n.r, b[:size]); err != nil {
			return 0, errNBT
		}
		return int64(binary.LittleEndian.Uint64(b[:])), nil
	}
	if _, err := io.ReadFull(n.r, b[8-size:]); err != nil {
		return 0, errNBT
	}
	return int64(binary.BigEndian.Uint64(b[:])), nil
}

func (n nbt) text() (string, error) {
	size, err := n.number(2)
	if err != nil {
		return "", err
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(n.r, b); err != nil {
		return "", errNBT
	}
	return string(b), nil
}

// find looks for a text inside the compound that the reader is in.
func (n nbt) find(path []string) (string, error) {
	for {
		t, err := n.r.ReadByte()
		if err != nil {
			return "", errNBT
		}
		if t == 0 {
			return "", nil
		}
		name, err := n.text()
		if err != nil {
			return "", err
		}
		if name == path[0] {
			if len(path) == 1 && t == 8 {
				return n.text()
			}
			if len(path) > 1 && t == 10 {
				return n.find(path[1:])
			}
		}
		if err := n.skip(t, 0); err != nil {
			return "", err
		}
	}
}

func (n nbt) skip(t byte, depth int) error {
	if depth > 512 { // the format's own limit
		return errNBT
	}
	discard := func(size int64) error {
		if _, err := io.CopyN(io.Discard, n.r, size); err != nil {
			return errNBT
		}
		return nil
	}
	switch t {
	case 1, 2, 3, 4, 5, 6:
		return discard([]int64{1, 2, 4, 8, 4, 8}[t-1])
	case 8:
		_, err := n.text()
		return err
	case 7, 11, 12:
		count, err := n.number(4)
		if err != nil || count > 1<<31-1 {
			return errNBT
		}
		return discard(count * map[byte]int64{7: 1, 11: 4, 12: 8}[t])
	case 9:
		of, err := n.r.ReadByte()
		if err != nil {
			return errNBT
		}
		count, err := n.number(4)
		if err != nil || count > 1<<31-1 || (of == 0 && count > 0) {
			return errNBT
		}
		for range count {
			if err := n.skip(of, depth+1); err != nil {
				return err
			}
		}
		return nil
	case 10:
		for {
			of, err := n.r.ReadByte()
			if err != nil {
				return errNBT
			}
			if of == 0 {
				return nil
			}
			if _, err := n.text(); err != nil {
				return err
			}
			if err := n.skip(of, depth+1); err != nil {
				return err
			}
		}
	}
	return errNBT
}
