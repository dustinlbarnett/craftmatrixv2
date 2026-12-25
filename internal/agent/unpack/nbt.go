package unpack

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"strings"
)

var errNBT = errors.New("not a valid level.dat")

// nbt reads just enough of Minecraft's binary format to find one text value.
type nbt struct{ r *bufio.Reader }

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
	n := nbt{in}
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
