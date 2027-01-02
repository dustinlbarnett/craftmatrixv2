package ops

import (
	"context"
	"io"
	"strings"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/volume"
)

// worldFolders returns the folders in the volume that make up the world. Those
// of a Java server are at its top. Paper has the Nether and the End in folders next to it.
func (s Spec) worldFolders(level string) []string {
	if s.Software == "paper" {
		return []string{level, level + "_nether", level + "_the_end"}
	}
	if s.bedrock() {
		return []string{bedrockWorld}
	}
	return []string{level}
}

// unpackWorld puts the world of an upload into the volume, next to the files in
// use and under the name that the server's own world has. The name can
// therefore stay as it is.
func (a *attempt) unpackWorld(ctx context.Context) error {
	v := a.rec.volume()
	if a.level = bedrockWorldName; !a.rec.Spec.bedrock() {
		files, err := a.readTexts(ctx, v, []string{"server.properties"})
		if err != nil {
			return err
		}
		a.level = a.Import.LevelName(files["server.properties"])
	}
	if !volume.Clean(a.level) || strings.Contains(a.level, "/") || volume.Aside(a.level) {
		return core.Failf("command_failed", "The world of this server is not in a folder of its own at the top of its files, so it cannot be replaced")
	}
	// What an earlier change could not delete must not look like files to bring back.
	if _, err := a.files.Do(ctx, v, volume.Request{Op: "clean"}, nil); err != nil {
		return engineError(err)
	}
	a.rec.Trial.World = true
	if err := a.save(); err != nil {
		return err
	}
	return a.putFiles(ctx, a.rec, func(w io.Writer) error {
		return a.Import.WriteTar(ctx, a.change.in.UploadID, a.change.in.World, a.rec.Spec, volume.NewFiles+"/"+a.level, w)
	})
}

// replaceWorld puts the unpacked world to use. The server is stopped.
func (a *attempt) replaceWorld(ctx context.Context) error {
	a.rec.Trial.Stopped = true // so that undoing it also ends a server that was down before
	if err := a.save(); err != nil {
		return err
	}
	_, err := a.files.Do(ctx, a.rec.volume(), volume.Request{Op: "swap", Paths: a.rec.Spec.worldFolders(a.level)}, nil)
	return engineError(err)
}
