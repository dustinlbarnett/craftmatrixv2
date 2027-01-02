package ops

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
)

// commandTime is how long a command may take to answer.
const commandTime = 30 * time.Second

// runCommand passes a line on to the console of a server. The contract keeps
// it to one line that does not begin with a dash.
func (o *Ops) runCommand(r *http.Request, i Record) (any, error) {
	var in struct {
		Command string `json:"command"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil || in.Command == "" {
		return nil, core.Refusef(400, "invalid_request", "command is needed")
	}
	out, err := o.command(r.Context(), i, in.Command)
	return map[string]any{"output": out}, err
}

// command returns the answer of a Java server. Bedrock servers answer only in
// their log, so there it is nil.
func (o *Ops) command(ctx context.Context, r Record, line string) (*string, error) {
	switch {
	case r.Spec.proxy():
		return nil, core.Refusef(400, "invalid_request", "A proxy takes no commands")
	case r.SavesPaused && changesSaving(line):
		return nil, core.Refusef(409, "instance_busy", "A backup is copying the world, so this has to wait until it is done")
	}
	name := containerName(r.ID)
	c, err := o.engine.Inspect(ctx, name)
	if err != nil {
		return nil, err
	}
	if !c.Up() {
		return nil, core.Refusef(409, "not_running", "The server is not running")
	}
	var out *string
	if r.Spec.bedrock() {
		err = o.send(ctx, name, line)
	} else {
		var text string
		text, err = o.rconFor(ctx, commandTime, name, line)
		out = &text
	}
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		return nil, core.Refusef(409, "command_failed", "The server did not answer in time. It may still carry out the command, so look at its log")
	}
	return nil, core.Refusef(409, "command_failed", "The server takes no commands now. Try again once it has started")
}

// changesSaving finds the commands that would let a server write its world
// while a backup copies it, or that end the pause of the backup.
func changesSaving(line string) bool {
	word, _, _ := strings.Cut(strings.TrimLeft(line, "/ "), " ")
	switch strings.TrimPrefix(strings.ToLower(word), "minecraft:") {
	case "save-on", "save-off", "save-all", "save":
		return true
	}
	return false
}
