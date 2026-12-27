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
// returns the size of the files in it.
func (c *Client) Archive(ctx context.Context, v Volume, file string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, backupTime)
	defer cancel()
	out, err := c.run(ctx, v, Request{Op: "archive", File: backupFile}, nil, file+":"+backupFile)
	return out.Bytes, err
}

// Unpack writes such a file into the volume, next to the files in use. The
// requests swap, unswap and clean go on from there.
func (c *Client) Unpack(ctx context.Context, v Volume, file string) error {
	ctx, cancel := context.WithTimeout(ctx, backupTime)
	defer cancel()
	_, err := c.run(ctx, v, Request{Op: "unpack", File: backupFile}, nil, file+":"+backupFile+":ro")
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
