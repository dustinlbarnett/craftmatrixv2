package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
)

// The image runs the server as this user, and its console pipe takes no other.
const serverUser = "1000"

// rcon runs one server command through rcon-cli inside the container. The
// image keeps the password, so the agent never sees it.
func (o *Ops) rcon(ctx context.Context, name, command string) (string, error) {
	return o.rconFor(ctx, 15*time.Second, name, command)
}

func (o *Ops) rconFor(ctx context.Context, limit time.Duration, name, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out, err := o.engine.Exec(ctx, name, "", "rcon-cli", command)
	return colors.ReplaceAllString(out, ""), err
}

var colors = regexp.MustCompile("\x1b\\[[0-9;]*m|§.")

// plain removes control characters and color codes from a text for players.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(strings.ReplaceAll(s, "§", ""))
}

var statusRE = regexp.MustCompile(`version=(.*?) online=(\d+) max=(\d+)`)

// ping asks for the Minecraft status from inside the container, because the
// port of a proxied server is not published. Both images have mc-monitor.
func (o *Ops) ping(ctx context.Context, r Record) (core.Players, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	command := []string{"mc-monitor", "status", "-host", "localhost", "-port", strconv.Itoa(gamePort), "-timeout", "10s"}
	if r.Spec.bedrock() {
		command = []string{"mc-monitor", "status-bedrock", "-host", "127.0.0.1", "-port", strconv.Itoa(bedrockPort)}
	}
	out, err := o.engine.Exec(ctx, containerName(r.ID), "", command...)
	if err != nil {
		return core.Players{}, err
	}
	m := statusRE.FindStringSubmatch(out)
	if m == nil {
		return core.Players{}, fmt.Errorf("unexpected status answer %q", out)
	}
	online, _ := strconv.Atoi(m[2])
	most, _ := strconv.Atoi(m[3])
	return core.Players{Online: online, Max: most}, nil
}

// crashed reports whether the container ended on its own since startedAt. The
// restart policy may already have started it again.
func crashed(c engine.Container, startedAt string) bool {
	return !c.Up() || c.State.StartedAt != startedAt
}

// waitHealthy waits until the server answers a status ping.
func (o *Ops) waitHealthy(ctx context.Context, r Record, note func(string)) error {
	name, begin := containerName(r.ID), time.Now()
	ctx, cancel := context.WithTimeoutCause(ctx, o.HealthTimeout, errTooSlow)
	defer cancel()
	first, err := o.engine.Inspect(ctx, name)
	if err != nil {
		return engineError(err)
	}
	for {
		p, err := o.ping(ctx, r)
		c, ierr := o.engine.Inspect(ctx, name)
		switch {
		case err == nil && ierr == nil && !crashed(c, first.State.StartedAt):
			o.seen.saw(r.ID, c, p, nil)
			note(fmt.Sprintf("Answered after %d seconds", int(time.Since(begin).Seconds())))
			return nil
		case ierr == nil && crashed(c, first.State.StartedAt):
			msg := "The server ended while starting"
			if !c.Up() && c.State.ExitCode != 0 { // the engine may already try again
				msg += fmt.Sprintf(", with exit code %d", c.State.ExitCode)
			}
			if c.State.OOMKilled {
				msg = "The server ran out of memory while starting. Give it more memory"
			}
			return o.withLog(name, core.Failf("start_failed", "%s", msg))
		}
		select {
		case <-ctx.Done():
			if context.Cause(ctx) != errTooSlow {
				return ctx.Err()
			}
			return o.withLog(name, core.Failf("health_check_failed", "The server did not answer a status ping within %s", o.HealthTimeout))
		case <-time.After(2 * o.Poll): // each ping starts a process in the container
		}
	}
}

var errTooSlow = errors.New("health check timed out")

// withLog adds the last lines of the container to an error.
func (o *Ops) withLog(name string, e *core.OpError) *core.OpError {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lines, err := o.engine.Logs(ctx, name, 60)
	if err != nil {
		lines = []string{"The log could not be read: " + err.Error()}
	}
	for i := range lines {
		lines[i] = colors.ReplaceAllString(lines[i], "")
	}
	e.LogTail = lines
	return e
}

// warn tells players about the stop and waits. It returns early when nobody
// is online.
func (o *Ops) warn(ctx context.Context, r Record, seconds int, message string) (string, error) {
	if seconds == 0 {
		return "No warning was asked for", nil
	}
	p, err := o.ping(ctx, r)
	if err == nil && p.Online == 0 {
		return "No players were online, so there was nobody to wait for", nil
	}
	end := time.Now().Add(time.Duration(seconds) * time.Second)
	for _, left := range append([]int{seconds}, countdown(seconds)...) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Until(end.Add(-time.Duration(left) * time.Second))):
		}
		text := fmt.Sprintf("%s in %d seconds", message, left)
		if err := o.say(ctx, r, text); err != nil && left == seconds {
			// Without a warning, there is no reason to wait.
			return "Players could not be warned, because the server does not take commands", nil
		}
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(time.Until(end)):
	}
	return fmt.Sprintf("Warned %d players", p.Online), nil
}

func (o *Ops) say(ctx context.Context, r Record, text string) error {
	if r.Spec.bedrock() {
		return o.send(ctx, containerName(r.ID), "say "+text)
	}
	_, err := o.rcon(ctx, containerName(r.ID), "say "+text)
	return err
}

func countdown(from int) (out []int) {
	for _, n := range []int{1800, 900, 600, 300, 120, 60, 30, 10, 5} {
		if n < from {
			out = append(out, n)
		}
	}
	return out
}

// stop ends a server or proxy cleanly and never kills it. It waits after each
// way of asking, and tries the next one only if the request was not delivered.
func (o *Ops) stop(ctx context.Context, r Record, timeout time.Duration) (string, error) {
	name := containerName(r.ID)
	before, err := o.engine.Inspect(ctx, name)
	if err != nil {
		return "", engineError(err)
	}
	if !before.Up() {
		if before.State.Status == "restarting" {
			// Between two tries of a crashing server. Nothing runs, so there is
			// nothing to save.
			return "The server was crashing and is now stopped", engineError(o.engine.Signal(ctx, name, "SIGKILL"))
		}
		return "The server was not running", nil
	}
	how, delivered, begin := "", false, time.Now()
	ask := func() error {
		if r.Spec.bedrock() {
			if err := o.send(ctx, name, "stop"); err == nil {
				how, delivered = "the server console", true
				return nil
			}
		} else if !r.Spec.proxy() {
			if _, err := o.rcon(ctx, name, "stop"); err == nil {
				how, delivered = "RCON", true
				return nil
			}
			c, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			if _, err := o.engine.Exec(c, name, serverUser, "mc-send-to-console", "stop"); err == nil {
				how, delivered = "the server console", true
				return nil
			}
		}
		if how == "" { // once is enough
			how = "a termination signal"
			delivered = r.Spec.proxy()
			return o.engine.Signal(ctx, name, "SIGTERM")
		}
		return nil
	}
	if err := ask(); err != nil {
		if c, e := o.engine.Inspect(ctx, name); e != nil || c.Up() {
			return "", engineError(err)
		}
	}
	deadline, again := begin.Add(timeout), time.Now().Add(10*time.Second)
	for {
		c, err := o.engine.Inspect(ctx, name)
		if err != nil && ctx.Err() == nil {
			return "", engineError(err)
		}
		if err == nil && !c.Up() {
			if c.State.Status == "restarting" {
				o.engine.Signal(ctx, name, "SIGKILL")
			}
			return fmt.Sprintf("Stopped through %s after %d seconds", how, int(time.Since(begin).Seconds())), nil
		}
		if err == nil && c.State.StartedAt != before.State.StartedAt {
			// It ended with an error code, and the restart policy started it
			// again. The old run has saved, and the new one has only just begun.
			if err := o.engine.Signal(ctx, name, "SIGKILL"); err != nil {
				return "", engineError(err)
			}
			before = c
			continue
		}
		if time.Now().After(deadline) {
			return "", o.withLog(name, core.Failf("stop_timeout", "The server still runs after %d seconds. It was not killed and may still stop by itself", int(timeout.Seconds())))
		}
		if !delivered && time.Now().After(again) {
			// A server that is still starting takes no commands yet and ignores
			// the signal, so ask again until it listens.
			_ = ask()
			again = time.Now().Add(10 * time.Second)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(o.Poll / 2):
		}
	}
}

type playerChange struct {
	Action string `json:"action"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

var playerCommands = map[string]string{"whitelist_add": "whitelist add", "whitelist_remove": "whitelist remove",
	"operator_add": "op", "operator_remove": "deop", "ban": "ban", "unban": "pardon"}

// changePlayer runs one player command. The server answers in plain text, so
// a refusal is recognized by its words.
func (o *Ops) changePlayer(ctx context.Context, name string, c playerChange) error {
	command := playerCommands[c.Action] + " " + c.Name
	if reason := plain(c.Reason); c.Action == "ban" && reason != "" {
		command += " " + reason
	}
	out, err := o.rcon(ctx, name, command)
	if err != nil {
		return err
	}
	if refused(out, c) {
		return errors.New(strings.TrimSpace(out))
	}
	return nil
}

// refused looks for the words of a refusal in an answer. The answer may repeat
// the name and the reason, which can have such words too.
func refused(out string, c playerChange) bool {
	low := strings.ToLower(out)
	for _, said := range []string{plain(c.Reason), c.Name} {
		if said != "" {
			low = strings.ReplaceAll(low, strings.ToLower(said), "")
		}
	}
	for _, bad := range []string{"does not exist", "unknown", "incorrect argument", "could not", "couldn't", "error"} {
		if strings.Contains(low, bad) {
			return true
		}
	}
	return false
}

// playerLists reads the server's own files.
func playerLists(files map[string]string) (map[string]any, error) {
	type entry struct{ Name, Reason string }
	read := func(name string) (out []entry, err error) {
		if files[name] == "" {
			return nil, nil
		}
		if err := json.Unmarshal([]byte(files[name]), &out); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		return out, nil
	}
	names := func(list []entry) []string {
		out := []string{}
		for _, e := range list {
			out = append(out, e.Name)
		}
		return out
	}
	white, err1 := read("whitelist.json")
	ops, err2 := read("ops.json")
	banned, err3 := read("banned-players.json")
	if err := errors.Join(err1, err2, err3); err != nil {
		return nil, err
	}
	bans := []map[string]any{}
	for _, b := range banned {
		item := map[string]any{"name": b.Name, "reason": nil}
		if b.Reason != "" {
			item["reason"] = b.Reason
		}
		bans = append(bans, item)
	}
	return map[string]any{"whitelist": names(white), "operators": names(ops), "bans": bans}, nil
}

func engineError(err error) error {
	if err == nil {
		return nil
	}
	if e := (*core.OpError)(nil); errors.As(err, &e) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if engine.IsNotFound(err) {
		return core.Failf("container_missing", "The container of this instance no longer exists. It was removed outside the platform")
	}
	return core.Failf("engine_error", "%v", err)
}
