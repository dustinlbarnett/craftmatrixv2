package unpack

import (
	"archive/tar"
	"context"
	"io"
	"path"
	"slices"
	"strings"
	"time"
)

// Request says how to unpack an upload.
type Request struct {
	UploadID string
	World    *string // a path from the inspection, or nil for the first one
	Software string  // paper, fabric, forge, neoforge, bedrock or velocity
	// Folder leaves out everything but the world, and gives the place in the
	// volume where it goes. The dimensions next to a world go next to it.
	Folder string
}

const owner = 1000 // the user that servers run as in the image

// LevelName returns the folder of the world that a server.properties names.
func LevelName(properties string) string {
	level := "world"
	for _, p := range readProperties(properties) {
		if p.key == "level-name" && p.value != "" {
			level = p.value
		}
	}
	return level
}

// WriteTar writes the files of an upload as a tar stream with paths relative
// to the new volume. The archive is checked again while it is read. It holds
// only directories and regular files. On an error the stream is incomplete, so
// the volume must be thrown away.
func (s *Store) WriteTar(ctx context.Context, r Request, w io.Writer) error {
	u, release, err := s.use(r.UploadID)
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	state, in, p := u.state(), u.Inspection, u.Plan
	s.mu.Unlock()
	if state != "ready" {
		return refuse(409, "archive_invalid", "The upload is not ready")
	}
	if (u.Content == "proxy") != (r.Software == "velocity") {
		return invalid("The files are not for this kind of server")
	}

	m := &mapping{plan: p, content: u.Content, vanilla: r.Software != "paper"}
	switch {
	case r.World != nil:
		if m.from = *r.World; !slices.ContainsFunc(in.Worlds, func(w World) bool { return w.Path == m.from }) {
			return invalid("There is no world %q in the files", short(m.from))
		}
	case len(in.Worlds) > 0:
		m.from = in.Worlds[0].Path
	}
	if m.to = "world"; u.Content == "server" && m.from != "" {
		m.to = m.from // plugins may know the world by its name
	}
	if r.Folder != "" {
		if m.from == "" {
			return invalid("There is no world in the files")
		}
		m.to, m.content = r.Folder, "world"
	}

	for _, w := range in.Worlds {
		m.bedrock = m.bedrock || w.Path == m.from && w.Edition == bedrock
	}
	if m.from != "" && m.bedrock != (r.Software == bedrock) {
		return invalid("The world is from the other edition of Minecraft than the server")
	}
	if r.Software == bedrock && r.Folder == "" {
		return invalid("A Bedrock server only takes a world")
	}

	src, err := s.source(u)
	if err != nil {
		return err
	}
	defer src.Close()
	lim, err := s.limits()
	if err != nil {
		return err
	}
	if in.UnpackedBytes > lim.bytes {
		return lim.over
	}

	sink, found := &sink{w: w}, false
	out := &output{w: tar.NewWriter(sink), dirs: map[string]bool{}}
	_, _, err = walk(ctx, src, lim, false, func(e entry, body io.Reader) error {
		if !e.dir && (path.Base(e.name) == "session.lock" || m.bedrock && strings.HasSuffix(e.name, "db/LOCK")) && isLocked(body) {
			return invalid("%q is in use. Stop the old server first, so that its world is complete", e.name)
		}
		to := m.dest(e.name)
		switch {
		case to == "":
			return nil
		case e.dir:
			return out.dir(to, e.mod)
		case to == "server.properties" && m.content == "server":
			if e.size > maxText {
				return invalid("%q is too large for a settings file", e.name)
			}
			b, err := io.ReadAll(body)
			if err != nil {
				return err
			}
			return out.text(to, cleanProperties(string(b), m.to))
		}
		found = found || to == m.to+"/level.dat"
		return out.file(to, e.size, e.mod, body)
	})
	if sink.err != nil {
		return sink.err // the volume could not take the files, so do not blame the archive
	}
	if err != nil {
		return err
	}
	if r.Folder != "" && !found {
		return invalid("The world is not in the files any more") // the import folder can change
	}
	if r.Folder == "" && (u.Content == "world" || u.Content == "server" && !p.HasProperties) {
		if err := out.text("server.properties", cleanProperties("", m.to)); err != nil {
			return err
		}
	}
	return out.w.Close()
}

// sink remembers why writing failed.
type sink struct {
	w   io.Writer
	err error
}

func (s *sink) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	if err != nil && s.err == nil {
		s.err = err
	}
	return n, err
}

type output struct {
	w    *tar.Writer
	dirs map[string]bool
}

func (o *output) header(kind byte, name string, mode, size int64, mod time.Time) error {
	if mod.Unix() <= 0 || mod.After(time.Now().Add(24*time.Hour)) {
		mod = time.Now()
	}
	return o.w.WriteHeader(&tar.Header{Typeflag: kind, Name: name, Mode: mode, Size: size, Uid: owner, Gid: owner,
		ModTime: mod.Truncate(time.Second)})
}

// dir also writes the parents, because the engine would create them for root.
func (o *output) dir(name string, mod time.Time) error {
	if o.dirs[name] {
		return nil
	}
	if i := strings.LastIndexByte(name, '/'); i > 0 {
		if err := o.dir(name[:i], mod); err != nil {
			return err
		}
	}
	o.dirs[name] = true
	return o.header(tar.TypeDir, name+"/", 0o755, 0, mod)
}

func (o *output) file(name string, size int64, mod time.Time, body io.Reader) error {
	if i := strings.LastIndexByte(name, '/'); i > 0 {
		if err := o.dir(name[:i], mod); err != nil {
			return err
		}
	}
	if err := o.header(tar.TypeReg, name, 0o644, size, mod); err != nil {
		return err
	}
	_, err := io.Copy(o.w, body)
	return err
}

func (o *output) text(name, content string) error {
	return o.file(name, int64(len(content)), time.Now(), strings.NewReader(content))
}
