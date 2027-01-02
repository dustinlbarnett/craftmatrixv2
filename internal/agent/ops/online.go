package ops

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
)

// onlinePlayers is who plays on a server now. A server with many players can
// cut its list off, so Names can have fewer than Online.
type onlinePlayers struct {
	Online int               `json:"online"`
	Names  []string          `json:"names"`
	ids    map[string]string // the names by id, only on Java servers
}

func (p onlinePlayers) find(name string) (string, bool) {
	for _, n := range p.Names {
		if strings.EqualFold(n, name) {
			return n, true
		}
	}
	return "", false
}

var (
	// Up to Minecraft 1.12 and on Bedrock, the numbers look like 2/20.
	onlineRE = regexp.MustCompile(`There are (\d+)(?: of a max(?: of)? |/)\d+ players online:`)
	// The plain list shows names with the prefix of a team, the one with ids does not.
	nameAndID = regexp.MustCompile(`([^\s,()]+) \(([0-9a-fA-F-]{36})\)`)
)

// javaOnline reads the answer to `list uuids`.
func javaOnline(out string) (p onlinePlayers, ok bool) {
	at := onlineRE.FindStringSubmatchIndex(out)
	if at == nil {
		return p, false
	}
	p.Online, _ = strconv.Atoi(out[at[2]:at[3]])
	p.Names, p.ids = []string{}, map[string]string{}
	for _, m := range nameAndID.FindAllStringSubmatch(out[at[1]:], -1) {
		p.Names = append(p.Names, m[1])
		p.ids[strings.ToLower(m[2])] = m[1]
	}
	return p, true
}

// bedrockOnline reads the answer to `list` from the log. The names are in the
// line after the numbers. It is not ok while that line is missing.
func bedrockOnline(lines []string) (p onlinePlayers, ok bool) {
	for i, line := range lines {
		m := onlineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		p = onlinePlayers{Names: []string{}}
		p.Online, _ = strconv.Atoi(m[1])
		if p.Online == 0 {
			return p, true
		}
		if i+1 == len(lines) {
			return p, false
		}
		for name := range strings.SplitSeq(lines[i+1], ",") {
			if name = strings.TrimSpace(name); name != "" {
				p.Names = append(p.Names, name)
			}
		}
		if len(p.Names) != p.Online { // another line came between
			p.Names = []string{}
		}
		return p, true
	}
	return p, false
}

var errNoCommands = core.Refusef(409, "command_failed", "The server takes no commands now. Try again once it has started")

// online asks a server who plays on it.
func (o *Ops) online(ctx context.Context, r Record) (p onlinePlayers, err error) {
	name, ok := containerName(r.ID), false
	if r.Spec.bedrock() {
		_, err = o.ask(ctx, name, "list", 5*time.Second, func(lines []string) bool {
			p, ok = bedrockOnline(lines)
			return ok
		})
		if err != nil || p.Names == nil {
			return p, errNoCommands
		}
		return p, nil
	}
	for _, command := range r.Spec.gameCommand("list uuids") {
		out, err := o.rcon(ctx, name, command)
		if err != nil {
			return p, errNoCommands
		}
		if p, ok = javaOnline(out); ok {
			return p, nil
		}
	}
	return p, core.Refusef(409, "command_failed", "The server did not say who is online")
}

// gameCommand returns the ways to run one of the game's own commands. Plugins
// of Paper can replace those, but not under their full names.
func (s Spec) gameCommand(command string) []string {
	if s.Software == "paper" {
		return []string{"minecraft:" + command, command}
	}
	return []string{command}
}

func (o *Ops) needRunning(ctx context.Context, r Record) error {
	if r.Spec.proxy() {
		return core.Refusef(400, "invalid_request", "A proxy has no players of its own")
	}
	c, err := o.engine.Inspect(ctx, containerName(r.ID))
	if err != nil {
		return err
	}
	if !c.State.Running {
		return core.Refusef(409, "not_running", "The server is not running")
	}
	return nil
}

func (o *Ops) listOnline(r *http.Request, i Record) (any, error) {
	ctx := r.Context()
	if err := o.needRunning(ctx, i); err != nil {
		return nil, err
	}
	// Each command leaves lines in the log of the server, and a ping does not.
	if p, err := o.ping(ctx, i); err == nil && p.Online == 0 {
		return onlinePlayers{Names: []string{}}, nil
	}
	return o.online(ctx, i)
}

var plainName = regexp.MustCompile(`^[A-Za-z0-9_.+-]+$`)

// kickCommand disconnects a player. Names of Bedrock players can have spaces.
func kickCommand(name, reason string) string {
	if !plainName.MatchString(name) {
		name = `"` + name + `"`
	}
	return strings.TrimSpace("kick " + name + " " + plain(reason))
}

// kickPlayer only takes the name of someone who is online, so nothing else
// can get into the command.
func (o *Ops) kickPlayer(r *http.Request, i Record) (any, error) {
	var in struct {
		Name   string `json:"name"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, core.Refusef(400, "invalid_request", "%v", err)
	}
	ctx := r.Context()
	if err := o.needRunning(ctx, i); err != nil {
		return nil, err
	}
	p, err := o.online(ctx, i)
	if err != nil {
		return nil, err
	}
	before := p.Online
	name, ok := p.find(in.Name)
	if !ok {
		return nil, core.Refusef(404, "not_found", "%s is not online", in.Name)
	}
	command := kickCommand(name, in.Reason)
	if i.Spec.bedrock() {
		err = o.send(ctx, containerName(i.ID), command)
	} else {
		_, err = o.rcon(ctx, containerName(i.ID), i.Spec.gameCommand(command)[0])
	}
	if err != nil {
		return nil, errNoCommands
	}
	// The words of the answer differ between servers, so look who is left.
	for range 3 {
		if p, err = o.online(ctx, i); err == nil {
			if _, still := p.find(name); !still && (len(p.Names) == p.Online || p.Online < before) {
				return nil, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	if err != nil {
		return nil, err
	}
	return nil, core.Refusef(409, "command_failed", "The server did not disconnect %s", name)
}
