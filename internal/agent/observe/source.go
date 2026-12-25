package observe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"time"

	"craftmatrix/internal/observe/logstore"
)

// piece is a line, or a part of a long one.
type piece struct {
	stream string
	at     int64
	text   []byte
	end    bool // the line ends here
	sum    uint64
}

// source delivers the output of a container from a time on.
type source interface {
	// next waits for a piece. It returns io.EOF after the last one.
	next() (piece, error)
	// idle reports whether next would wait now.
	idle() bool
	Close() error
}

// open returns the output of a container, with everything at or after since.
// With follow it goes on until the container stops or ctx ends.
//
// Podman's API leaves out lines when the log file is replaced, which happens
// each time it is full, so its file is read directly. Docker keeps old files
// and delivers them all, and the agent could not read them anyway.
func (e *engine) open(ctx context.Context, id string, since int64, follow bool) (source, error) {
	d, err := e.inspect(ctx, id)
	if err != nil {
		return nil, err
	}
	if filepath.Base(d.LogPath) == "ctr.log" {
		if f, err := os.Open(d.LogPath); err == nil {
			return &fileSource{ctx: ctx, path: d.LogPath, since: since, follow: follow, file: f, in: bufio.NewReaderSize(f, 64<<10)}, nil
		}
	}
	body, err := e.logs(ctx, id, since, follow)
	if err != nil {
		return nil, err
	}
	return &apiSource{body, bufio.NewReaderSize(body, 64<<10)}, nil
}

// apiSource reads the frames that Docker's API sends.
type apiSource struct {
	io.Closer
	in *bufio.Reader
}

func (s *apiSource) idle() bool { return s.in.Buffered() == 0 }

func (s *apiSource) next() (piece, error) {
	var h [8]byte
	if _, err := io.ReadFull(s.in, h[:]); err != nil {
		return piece{}, err
	}
	n := binary.BigEndian.Uint32(h[4:])
	if h[0] > 2 || n > maxFrame {
		return piece{}, errors.New("the engine's log stream has an unknown format")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(s.in, b); err != nil {
		return piece{}, err
	}
	stamp, text, _ := bytes.Cut(b, []byte(" "))
	at, err := time.Parse(time.RFC3339Nano, string(bytes.TrimSuffix(stamp, []byte("\n"))))
	if err != nil {
		return piece{}, fmt.Errorf("the engine's log stream has no time: %w", err)
	}
	p := piece{stream: logstore.Stdout, at: at.UnixNano(), sum: checksum(h[:1], b)}
	if h[0] == 2 {
		p.stream = logstore.Stderr
	}
	p.text, p.end = bytes.CutSuffix(text, []byte("\n"))
	return p, nil
}

func checksum(parts ...[]byte) uint64 {
	h := fnv.New64a()
	for _, b := range parts {
		h.Write(b)
	}
	return h.Sum64()
}

const fileWait = 200 * time.Millisecond

// fileSource reads Podman's log file. A full file is replaced by an empty one
// of the same name, but what we have open can still be read to its end.
//
//	2026-01-31T12:00:00.123456789+00:00 stdout F a line
type fileSource struct {
	ctx    context.Context
	path   string
	since  int64
	follow bool
	file   *os.File
	in     *bufio.Reader
	part   []byte // a line that is not complete yet
}

func (s *fileSource) Close() error { return s.file.Close() }

func (s *fileSource) idle() bool { return s.in.Buffered() == 0 }

func (s *fileSource) next() (piece, error) {
	replaced := false
	for {
		b, err := s.in.ReadBytes('\n')
		s.part = append(s.part, b...)
		switch {
		case err == nil:
			p, ok := parseFileLine(s.part)
			s.part, replaced = nil, false
			if ok && p.at >= s.since {
				return p, nil
			}
		case err != io.EOF:
			return piece{}, err
		case replaced:
			// Read to the end once more after it was replaced, so it is complete.
			f, err := os.Open(s.path)
			if err != nil {
				return piece{}, err
			}
			s.file.Close()
			s.file, s.part, replaced = f, nil, false
			s.in.Reset(f)
		default:
			old, err1 := s.file.Stat()
			now, err2 := os.Stat(s.path)
			if errors.Is(err2, os.ErrNotExist) {
				return piece{}, io.EOF // the container was removed
			}
			if err := errors.Join(err1, err2); err != nil {
				return piece{}, err
			}
			if replaced = !os.SameFile(old, now); replaced {
				continue
			}
			if !s.follow {
				return piece{}, io.EOF
			}
			select {
			case <-s.ctx.Done():
				return piece{}, s.ctx.Err()
			case <-time.After(fileWait):
			}
		}
	}
}

func parseFileLine(b []byte) (piece, bool) {
	f := bytes.SplitN(bytes.TrimSuffix(b, []byte("\n")), []byte(" "), 4)
	if len(f) != 4 {
		return piece{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, string(f[0]))
	if err != nil {
		return piece{}, false
	}
	p := piece{stream: logstore.Stdout, at: at.UnixNano(), text: f[3], end: string(f[2]) != "P", sum: checksum(b)}
	if string(f[1]) == logstore.Stderr {
		p.stream = logstore.Stderr
	}
	return p, true
}
