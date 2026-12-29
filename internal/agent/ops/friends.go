package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
)

// Consoles have no field for the address of a server, but list the games of
// friends. MCXboxBroadcast signs in to Xbox Live with an account of its own and
// shows the server as the game of that account. It only passes on the first
// messages of a player who joins. Playing goes straight to the server.
//
// It runs in a container beside the server's and shares its network, so it
// finds the server on the loopback address, and nothing new is open to anyone.

// friendsImage has only this tag. A new version of the game can need a new
// image, so it is looked up again whenever the server starts.
const friendsImage = "ghcr.io/mcxboxbroadcast/standalone:latest"

const (
	// friendsLabel is not instanceLabel, which means the server itself.
	friendsLabel   = "craftmatrix.friends"
	friendsOfLabel = "craftmatrix.friends-of" // the run of the server that it belongs to
	friendsMemory  = 512                      // MB
	friendsRetry   = time.Minute
	friendsPause   = 5 * time.Minute
	// Microsoft does not accept a code for longer.
	codeLife = 15 * time.Minute
)

// The program would otherwise remove friends who have not played for 15 days.
const friendsStart = `cat > config.yml <<'END'
session:
  remote-address: 127.0.0.1
  remote-port: "%d"
friend-sync:
  expiry:
    enabled: false
suppress-session-update-message: true
config-version: 9
END
exec java -Xmx256m -Dterminal.ansi=false -jar /opt/app/MCXboxBroadcastStandalone.jar`

func friendsName(id string) string { return containerName(id) + "-friends" }

func (s Spec) friends() bool {
	return s.bedrock() && s.Settings.FriendVisible != nil && *s.Settings.FriendVisible
}

// friends is what the agent remembers about the helpers of its servers.
type friends struct {
	mu  sync.Mutex
	all map[string]*friendsOf
}

type friendsOf struct {
	tending atomic.Bool
	// Held while the container is made or removed. Without its server's
	// container, Podman would not let that one go.
	sync.Mutex
	failure atomic.Pointer[friendsFailure]
}

type friendsFailure struct {
	why string
	at  time.Time
}

func (f *friends) of(id string) *friendsOf {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.all == nil {
		f.all = map[string]*friendsOf{}
	}
	if f.all[id] == nil {
		f.all[id] = &friendsOf{}
	}
	return f.all[id]
}

func friendsContainer(id, server, run string, memoryLimit bool) map[string]any {
	host := map[string]any{
		"Binds":         []string{friendsName(id) + ":/opt/app/config"},
		"NetworkMode":   "container:" + server,
		"RestartPolicy": map[string]any{"Name": "on-failure", "MaximumRetryCount": 3},
		"SecurityOpt":   []string{"no-new-privileges"},
		"CapDrop":       []string{"ALL"},
		"LogConfig":     map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "5m", "max-file": "2"}},
	}
	if memoryLimit {
		host["Memory"] = int64(friendsMemory) << 20
	}
	return map[string]any{
		"Image": friendsImage, "Entrypoint": []string{"sh", "-c", fmt.Sprintf(friendsStart, bedrockPort)}, "Cmd": []string{},
		"Labels":     map[string]string{friendsLabel: id, friendsOfLabel: run},
		"HostConfig": host,
	}
}

// ShowToFriends keeps a helper beside each running server that wants one,
// until ctx ends.
func (o *Ops) ShowToFriends(ctx context.Context) {
	for {
		for _, r := range o.store.all() {
			f := o.friends.of(r.ID)
			if !r.Spec.bedrock() || !f.tending.CompareAndSwap(false, true) {
				continue
			}
			go func() { // a download can take minutes
				defer f.tending.Store(false)
				err := o.tendFriends(ctx, r, f)
				if err == nil || ctx.Err() != nil {
					return
				}
				if old := f.failure.Load(); old == nil || old.why != err.Error() {
					slog.Error("a server cannot be shown to friends", "name", r.Spec.Name, "error", err)
				}
				f.failure.Store(&friendsFailure{err.Error(), time.Now()})
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (o *Ops) tendFriends(ctx context.Context, r Record, f *friendsOf) error {
	if _, yes := o.recovering.Load(r.ID); yes || r.Deploying || r.Trial != nil {
		return nil // what the server is going to be is not certain yet
	}
	run, err := o.serverRun(ctx, r)
	if err != nil {
		return err
	}
	c, err := o.engine.Inspect(ctx, friendsName(r.ID))
	if err != nil && !engine.IsNotFound(err) {
		return err
	}
	exists := err == nil
	broke, err := o.friendsBroke(ctx, r.ID, c)
	if err != nil {
		return err
	}
	if exists && !broke && r.Spec.friends() && run != "" && c.Config.Labels[friendsOfLabel] == run {
		f.failure.Store(nil)
		return nil
	}
	if exists {
		if err := o.dropFriends(ctx, r.ID); err != nil {
			return err
		}
	}
	if !r.Spec.friends() {
		f.failure.Store(nil)
		return o.forgetFriends(ctx, r.ID)
	}
	if !o.seen.answered(r.ID, run) {
		return nil // it would show the name of a sample server until its next look
	}
	if last := f.failure.Load(); last != nil && time.Since(last.at) < friendsRetry {
		return nil
	}
	if err := o.engine.Pull(ctx, friendsImage, nil); err != nil {
		if _, e := o.engine.ImageDigest(ctx, friendsImage); e != nil {
			return fmt.Errorf("MCXboxBroadcast could not be downloaded: %w", err)
		}
		slog.Warn("MCXboxBroadcast could not be updated, so the version on this host is used", "error", err)
	}
	e, err := o.engineInfo(ctx)
	if err != nil {
		return err
	}
	f.Lock()
	defer f.Unlock()
	// The download took a while.
	now, ok := o.store.get(r.ID)
	if !ok || now.Trial != nil || !now.Spec.friends() {
		return nil
	}
	if again, err := o.serverRun(ctx, r); err != nil || again != run {
		return err
	}
	if err := o.engine.CreateVolume(ctx, friendsName(r.ID), map[string]string{friendsLabel: r.ID}); err != nil {
		return err
	}
	if err := o.engine.Create(ctx, friendsName(r.ID), friendsContainer(r.ID, containerName(r.ID), run, e.MemoryLimit)); err != nil {
		return err
	}
	if err := o.engine.Start(ctx, friendsName(r.ID)); err != nil {
		return errors.Join(err, o.engine.Remove(ctx, friendsName(r.ID)))
	}
	f.failure.Store(nil)
	return nil
}

// friendsBroke reports whether a helper ended some time ago for a reason that
// can pass, such as no internet after a power cut. If it ended because nobody
// signed in, a person has to ask for another code.
func (o *Ops) friendsBroke(ctx context.Context, id string, c engine.Container) (bool, error) {
	if c.State.Status != "exited" {
		return false, nil
	}
	if at, err := time.Parse(time.RFC3339Nano, c.State.FinishedAt); err != nil || time.Since(at) < friendsPause {
		return false, nil
	}
	lines, err := o.engine.Lines(ctx, friendsName(id), 20000)
	if err != nil {
		return false, err
	}
	state := friendAccount(lines, true, time.Now()).State
	return state == "starting" || state == "signed_in", nil
}

// serverRun names one run of a server, or is empty while it does not run. Each
// run has a new network, which a helper from before does not see.
func (o *Ops) serverRun(ctx context.Context, r Record) (string, error) {
	c, err := o.engine.Inspect(ctx, containerName(r.ID))
	if engine.IsNotFound(err) || err == nil && !c.State.Running {
		return "", nil
	}
	return runName(c.ID, c.State.StartedAt), err
}

func runName(container, startedAt string) string { return container + " " + startedAt }

// dropFriends ends the helper of a server, if there is one. Its account stays.
func (o *Ops) dropFriends(ctx context.Context, id string) error {
	f := o.friends.of(id)
	f.Lock()
	defer f.Unlock()
	name := friendsName(id)
	c, err := o.engine.Inspect(ctx, name)
	if engine.IsNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if c.Up() && o.engine.Signal(ctx, name, "SIGTERM") == nil {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if c, err := o.engine.Inspect(ctx, name); err != nil || !c.Up() {
				break
			}
		}
	}
	return o.engine.Remove(ctx, name)
}

// forgetFriends deletes the sign-in of the account.
func (o *Ops) forgetFriends(ctx context.Context, id string) error {
	ok, err := o.engine.VolumeExists(ctx, friendsName(id))
	if err != nil || !ok {
		return err
	}
	return o.engine.RemoveVolume(ctx, friendsName(id))
}

// FriendAccount is the schema of the same name.
type FriendAccount struct {
	State   string  `json:"state"`
	Code    *string `json:"code"`
	Account *string `json:"account"`
	Problem *string `json:"problem"`
	Message *string `json:"message"`
}

// A gamertag can hold many things, so a line only counts if it starts like
// those of MCXboxBroadcast itself. A false code would give someone else the
// account.
var (
	friendsLine = `^\[[\d:]+ [A-Z]+\] (?:\[(?:Primary Session|Auth)\] )*`
	codeLine    = regexp.MustCompile(friendsLine + `To sign in, use a web browser to open the page https://\S+ and enter the code ([A-Z0-9]{6,12}) to authenticate\.$`)
	accountLine = regexp.MustCompile(friendsLine + `Successfully authenticated as (.{1,40}) \(\d+\) with \d+/\d+ friends$`)
	ageLine     = regexp.MustCompile(friendsLine + `Authentication failed due to the account requiring age verification\.`)
	hiddenLine  = regexp.MustCompile(friendsLine + `The privacy setting 'Others can see if you're online' is set to 'Only Me'`)
)

// friendAccount reads from the log of a helper whether it has an account.
func friendAccount(lines []engine.Line, running bool, now time.Time) FriendAccount {
	out := FriendAccount{State: "starting"}
	for _, l := range lines {
		text := colors.ReplaceAllString(l.Text, "")
		if m := codeLine.FindStringSubmatch(text); m != nil {
			out = FriendAccount{State: "code", Code: &m[1]}
			if now.Sub(l.At) >= codeLife {
				out = FriendAccount{State: "ended"}
			}
		} else if m := accountLine.FindStringSubmatch(text); m != nil {
			out = FriendAccount{State: "signed_in", Account: &m[1]}
		} else if ageLine.MatchString(text) {
			out = FriendAccount{State: "ended", Problem: new("age_check")}
		} else if hiddenLine.MatchString(text) {
			out.Problem = new("hidden")
		}
	}
	if !running {
		out.State, out.Code, out.Account = "ended", nil, nil
	}
	return out
}

func (o *Ops) readFriends(r *http.Request, i Record) (any, error) {
	if !i.Spec.friends() {
		return FriendAccount{State: "off"}, nil
	}
	run, err := o.serverRun(r.Context(), i)
	if err != nil {
		return nil, engineError(err)
	}
	if run == "" {
		return FriendAccount{State: "stopped"}, nil
	}
	c, err := o.engine.Inspect(r.Context(), friendsName(i.ID))
	if engine.IsNotFound(err) || err == nil && c.Config.Labels[friendsOfLabel] != run {
		out := FriendAccount{State: "starting"}
		if f := o.friends.of(i.ID).failure.Load(); f != nil {
			out = FriendAccount{State: "failed", Message: &f.why}
		}
		return out, nil
	} else if err != nil {
		return nil, engineError(err)
	}
	lines, err := o.engine.Lines(r.Context(), friendsName(i.ID), 20000)
	if err != nil {
		return nil, engineError(err)
	}
	return friendAccount(lines, c.Up() || c.State.Status == "restarting" || c.State.Status == "created", time.Now()), nil
}

// renewFriends starts the helper again, which asks for a new code if it has no
// account. It can forget the one that it has.
func (o *Ops) renewFriends(r *http.Request, i Record) (any, error) {
	var in struct {
		Forget bool `json:"forget"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, core.Refusef(400, "invalid_request", "%v", err)
	}
	if !i.Spec.friends() {
		return nil, core.Refusef(400, "invalid_request", "This server is not shown to friends")
	}
	if err := o.dropFriends(r.Context(), i.ID); err != nil {
		return nil, engineError(err)
	}
	if in.Forget {
		if err := o.forgetFriends(r.Context(), i.ID); err != nil {
			return nil, engineError(err)
		}
	}
	o.friends.of(i.ID).failure.Store(nil)
	return o.readFriends(r, i)
}
