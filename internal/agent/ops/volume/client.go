package volume

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"craftmatrix/internal/agent/ops/engine"
)

// ToolCommand is the argument that makes the agent program run Tool.
const ToolCommand = "volume-tool"

// ToolLabel marks the short-lived containers, so that leftovers can be removed.
// Its value is the owner.
const ToolLabel = "craftmatrix.tool"

// Client runs the tool for the agent.
type Client struct {
	Engine *engine.Engine
	Binary string // the agent program on this host. It must be statically linked
	Owner  string // tells the containers of two agents on one engine apart
}

// Volume is a data volume, and a local image to run the tool with. The image
// only provides the file system. None of its programs run.
type Volume struct {
	Name  string
	Image string
}

func (c *Client) container(ctx context.Context, v Volume, binds ...string) (string, error) {
	name := fmt.Sprintf("cm-tool-%d", time.Now().UnixNano())
	return name, c.Engine.Create(ctx, name, map[string]any{
		"Image": v.Image, "Entrypoint": []string{"/craftmatrix-agent"}, "Cmd": []string{ToolCommand},
		"User": "0:0", "WorkingDir": "/", "Labels": map[string]string{ToolLabel: c.Owner},
		"Healthcheck": map[string]any{"Test": []string{"NONE"}},
		"HostConfig": map[string]any{
			"Binds":       append([]string{c.Binary + ":/craftmatrix-agent:ro", v.Name + ":" + dataDir}, binds...),
			"NetworkMode": "none",
			"CapDrop":     []string{"ALL"},
			"CapAdd":      []string{"CHOWN", "DAC_OVERRIDE", "FOWNER"},
			// Without this, SELinux on Rocky Linux refuses the agent's program.
			"SecurityOpt": []string{"no-new-privileges", "label=disable"},
		},
	})
}

func (c *Client) remove(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = c.Engine.Remove(ctx, name) // leftovers are removed when the agent starts
}

// Do performs one request. blobs maps names used in Write.Blob to host files.
func (c *Client) Do(ctx context.Context, v Volume, in Request, blobs map[string]string) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return c.run(ctx, v, in, blobs)
}

// backupFile is where the tool finds the archive that it writes or reads.
const (
	backupFile = "/craftmatrix-backup"
	backupTime = 6 * time.Hour
)

// Archive writes the whole volume to a file on the host, which must exist, and
// returns the size of the files in it and a list of them, which is nil if there
// are too many. only can be nil.
func (c *Client) Archive(ctx context.Context, v Volume, file string, only *Only) (int64, *Index, error) {
	ctx, cancel := context.WithTimeout(ctx, backupTime)
	defer cancel()
	out, err := c.run(ctx, v, Request{Op: "archive", File: backupFile, Only: only}, nil, file+":"+backupFile)
	return out.Bytes, out.Index, err
}

// Unpack writes such a file into the volume, next to the files in use. The
// requests swap, unswap and clean go on from there. With take, it writes only
// that, and swap_parts and unswap_parts go on.
func (c *Client) Unpack(ctx context.Context, v Volume, file string, take ...Take) error {
	ctx, cancel := context.WithTimeout(ctx, backupTime)
	defer cancel()
	_, err := c.run(ctx, v, Request{Op: "unpack", File: backupFile, Take: take}, nil, file+":"+backupFile+":ro")
	return err
}

func (c *Client) run(ctx context.Context, v Volume, in Request, blobs map[string]string, binds ...string) (out Response, err error) {
	name, err := c.container(ctx, v, binds...)
	if err != nil {
		return out, err
	}
	defer c.remove(name)

	b, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(jobTar(pw, b, blobs)) }()
	err = c.Engine.PutTar(ctx, name, "/", pr)
	pr.Close()
	if err != nil {
		return out, err
	}
	if err := c.Engine.Start(ctx, name); err != nil {
		return out, err
	}
	code, err := c.Engine.Wait(ctx, name)
	if err != nil {
		return out, err
	}
	if code != 0 {
		lines, _ := c.Engine.Logs(ctx, name, 5)
		return out, fmt.Errorf("the volume tool ended with code %d: %s", code, lines)
	}
	if b, err = c.Engine.ReadFile(ctx, name, jobDir+"/response.json", 64<<20); err != nil {
		return out, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return out, err
	}
	if out.Code != "" {
		return out, &Refusal{out.Code, out.Error}
	}
	if out.Error != "" {
		return out, errors.New(out.Error)
	}
	return out, nil
}

func jobTar(w io.Writer, request []byte, blobs map[string]string) error {
	tw := tar.NewWriter(w)
	add := func(name string, size int64, r io.Reader) error {
		if err := tw.WriteHeader(&tar.Header{Name: jobDir[1:] + "/" + name, Typeflag: tar.TypeReg, Mode: 0o600, Size: size}); err != nil {
			return err
		}
		_, err := io.Copy(tw, r)
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: jobDir[1:] + "/", Typeflag: tar.TypeDir, Mode: 0o700}); err != nil {
		return err
	}
	if err := add("request.json", int64(len(request)), bytes.NewReader(request)); err != nil {
		return err
	}
	for name, file := range blobs {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err == nil {
			err = add(name, info.Size(), f)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

// PutTar unpacks a tar stream into the volume without keeping a copy on the
// host. The caller must have checked every path, link and size in it. Owner
// and mode come from the stream.
func (c *Client) PutTar(ctx context.Context, v Volume, r io.Reader) error {
	name, err := c.container(ctx, v) // never started
	if err != nil {
		return err
	}
	defer c.remove(name)
	return c.Engine.PutTar(ctx, name, dataDir, r)
}

// Send streams one file into the volume without keeping a copy on the host. It
// returns the name for Request.From, with which `place` puts it where it
// belongs. After an error, nothing is left in the volume.
func (c *Client) Send(ctx context.Context, v Volume, r io.Reader, size int64) (from string, err error) {
	from = fmt.Sprintf("%s%d", Incoming, time.Now().UnixNano())
	pr, pw := io.Pipe()
	broken := make(chan error, 1)
	go func() {
		tw := tar.NewWriter(pw)
		err := tw.WriteHeader(&tar.Header{Name: from, Typeflag: tar.TypeReg, Mode: 0o600, Uid: ServerID, Gid: ServerID, Size: size, ModTime: time.Now()})
		if err == nil {
			_, err = io.CopyN(tw, r, size)
		}
		if err == nil {
			err = tw.Close()
		}
		broken <- err
		pw.CloseWithError(err)
	}()
	err = c.PutTar(ctx, v, pr)
	pr.Close()
	if e := <-broken; e != nil && !errors.Is(e, io.ErrClosedPipe) {
		err = e // the reason, and not what the engine made of it
	}
	if err != nil {
		c.Discard(v, from)
	}
	return from, err
}

// Unzip unpacks a .zip file of the volume. It returns the name of the new
// folder for Request.From, with which `place` puts it at to, if nothing is
// there. keep bytes of the disk stay free. After an error, nothing is left.
func (c *Client) Unzip(ctx context.Context, v Volume, file, to string, keep int64) (from string, err error) {
	from = fmt.Sprintf("%s%d", Incoming, time.Now().UnixNano())
	if _, err = c.Do(ctx, v, Request{Op: "unzip", Paths: []string{file, to}, From: from, Keep: keep}, nil); err != nil {
		c.Discard(v, from) // the tool may have been stopped midway
	}
	return from, err
}

// Discard deletes what was sent or unzipped but not placed.
func (c *Client) Discard(v Volume, from string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, _ = c.Do(ctx, v, Request{Op: "place", From: from}, nil) // `place` also deletes what is left after two days
}

// Open returns a file or folder as a tar stream, in which the first part of
// every name is that of the file or folder. The empty path is the whole volume.
// The caller must have checked that no link is on the way.
func (c *Client) Open(ctx context.Context, v Volume, path string) (io.ReadCloser, error) {
	name, err := c.container(ctx, v) // never started
	if err != nil {
		return nil, err
	}
	body, err := c.Engine.GetTar(ctx, name, strings.TrimSuffix(dataDir+"/"+path, "/"))
	if err != nil {
		c.remove(name)
		return nil, err
	}
	return &opened{body, func() { c.remove(name) }}, nil
}

// Each reads regular files one after the other, for which the caller must have
// checked the same as for Open.
func (c *Client) Each(ctx context.Context, v Volume, paths []string, read func(path string, r io.Reader) error) error {
	if len(paths) == 0 {
		return nil
	}
	name, err := c.container(ctx, v) // never started
	if err != nil {
		return err
	}
	defer c.remove(name)
	for _, p := range paths {
		body, err := c.Engine.GetTar(ctx, name, dataDir+"/"+p)
		if err != nil {
			return err
		}
		tr := tar.NewReader(body)
		h, err := tr.Next()
		if err == nil && h.Typeflag == tar.TypeReg {
			err = read(p, tr)
		}
		body.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

type opened struct {
	io.ReadCloser
	remove func()
}

func (o *opened) Close() error {
	err := o.ReadCloser.Close()
	o.remove()
	return err
}

// RemoveLeftovers deletes tool containers that this agent created before the
// given time, which is when it was last stopped midway.
func (c *Client) RemoveLeftovers(ctx context.Context, before time.Time) error {
	list, err := c.Engine.List(ctx, map[string][]string{"label": {ToolLabel}})
	for _, s := range list {
		if s.Labels[ToolLabel] == c.Owner && s.Created < before.Unix() {
			err = errors.Join(err, c.Engine.Remove(ctx, s.ID))
		}
	}
	return err
}
