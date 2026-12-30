package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
	"craftmatrix/internal/agent/ops/volume"
	"craftmatrix/internal/bedrock"
)

// Bedrock servers differ from Java servers in most of what the agent does with
// them: there is no RCON, the lists of players are other files, and a running
// server has to say which parts of its files belong to a backup.

// The server keeps its worlds in one folder. The name of the world that it
// opens is always the same.
const (
	bedrockWorldName = "world"
	bedrockWorld     = "worlds/" + bedrockWorldName

	allowlistFile   = "allowlist.json"
	permissionsFile = "permissions.json"
	// namesFile remembers who the operators are, because the server's own list
	// only has their numbers.
	namesFile = ".craftmatrix-players.json"
)

var errNoPlugins = core.Refusef(400, "invalid_request", "A Bedrock server has add-ons, and not plugins")

func (s Spec) validateBedrock() error {
	bad := func(format string, a ...any) error { return core.Refusef(400, "invalid_request", format, a...) }
	set := s.Settings
	switch {
	case s.MinecraftVersion == nil || !bedrock.IsVersion(*s.MinecraftVersion):
		return bad("spec.minecraft_version has to be a complete Bedrock version, such as 1.26.71.1")
	case s.ForwardingSecret != nil || s.Network.ProxyNetwork != nil || s.Network.Bind != "public":
		return bad("a Bedrock server cannot be behind a proxy")
	case set.PVP != nil || set.Hardcore != nil:
		return bad("a Bedrock server has no setting for pvp or hardcore")
	case set.Gamemode != nil && *set.Gamemode == "spectator":
		return bad("a Bedrock server cannot start players in spectator mode")
	case set.ViewDistance != nil && *set.ViewDistance < bedrock.MinViewDistance:
		return bad("the view distance of a Bedrock server is at least %d", bedrock.MinViewDistance)
	}
	if set.PlayerAddress != nil {
		if _, err := playerAddress(*set.PlayerAddress); err != nil {
			return bad("player_address has to be an IP address")
		}
	}
	for k, v := range set.Properties {
		if why := bedrock.CheckProperty(k, v); why != "" {
			return bad("spec.settings.properties: %s", why)
		}
	}
	return nil
}

// playerAddress writes an address as the server expects it.
func playerAddress(s string) (string, error) {
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
		return "", fmt.Errorf("%q is not the address of a host", s)
	}
	if a = a.Unmap(); a.Is6() {
		return "[" + a.String() + "]", nil
	}
	return a.String(), nil
}

// ownAddress is the address with which this host reaches the internet. No
// packet is sent to find it out.
func ownAddress() string {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

// bedrockEnv turns the spec into the variables of the Bedrock image, which
// writes them to server.properties at each start.
func (s Spec) bedrockEnv() []string {
	set := s.Settings
	port := *s.Network.HostPort
	values := map[string]string{
		"texturepack-required": "true", // without its resource pack, an add-on shows blocks and items as missing
		"online-mode":          "true",
		// The errors of an add-on's scripts are otherwise nowhere to be seen.
		"content-log-console-output-enabled": "true",
		"allow-list":                         "false", // the server's own default is an empty list that lets nobody in
		"level-name":                         bedrockWorldName,
		"server-port":                        strconv.Itoa(bedrockPort),
		// Players first ask the TCP port where to go, and play through UDP. The
		// server cannot know how the host publishes it.
		"server-udp-ports": fmt.Sprintf("%d:%d", port, bedrockPort),
		// Without it, the server answers a status request with nothing, so the
		// agent could not see that it started. Its answers to games stay in the
		// container, unless lan.go passes them on.
		"enable-lan-visibility": "true",
	}
	maps.Copy(values, set.Properties)
	address := ownAddress()
	if set.PlayerAddress != nil {
		address = *set.PlayerAddress
	}
	if a, err := playerAddress(address); err == nil {
		values["server-public-ip"] = a
	}
	if set.MOTD != nil {
		values["server-name"] = plain(strings.ReplaceAll(*set.MOTD, ";", ",")) // the server does not accept a semicolon
	}
	if set.MaxPlayers != nil {
		values["max-players"] = strconv.Itoa(*set.MaxPlayers)
	}
	if set.Difficulty != nil {
		values["difficulty"] = *set.Difficulty
	}
	if set.Gamemode != nil {
		values["gamemode"] = *set.Gamemode
	}
	if set.WhitelistEnabled != nil {
		values["allow-list"] = strconv.FormatBool(*set.WhitelistEnabled)
	}
	if set.Seed != nil {
		values["level-seed"] = *set.Seed
	}
	if set.ViewDistance != nil {
		values["view-distance"] = strconv.Itoa(*set.ViewDistance)
	}
	out := []string{
		"EULA=TRUE", "VERSION=" + *s.MinecraftVersion, "DIRECT_DOWNLOAD_URL=" + bedrock.Download(*s.MinecraftVersion),
		// The image keeps copies of files from older versions, which only fill the
		// disk. With 0, its script fails on a new volume.
		"PACKAGE_BACKUP_KEEP=1",
	}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		out = append(out, bedrock.Variable(k)+"="+values[k])
	}
	return out
}

// ownVolume gives the top folder of the volume to the server. The Bedrock image
// runs the server as the owner of that folder, and otherwise as root.
func (o *Ops) ownVolume(ctx context.Context, r Record) error {
	files, err := o.readTexts(ctx, r.volume(), []string{namesFile})
	if err != nil {
		return err
	}
	if _, ok := files[namesFile]; !ok {
		// An engine gives an empty volume the owner that the folder has in the
		// image, so the volume must not be empty.
		if err := o.applyEdits(ctx, r.volume(), []edit{{namesFile, new("{}\n")}}); err != nil {
			return err
		}
	}
	_, err = o.files.Do(ctx, r.volume(), volume.Request{Op: "own"}, nil)
	return engineError(err)
}

// pingBedrock asks a server for its status, the way a player's game does.
func pingBedrock(ctx context.Context, address string, connect time.Duration) (answer, error) {
	ctx, cancel := context.WithTimeout(ctx, connect+5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/v1/join", nil)
	if err != nil {
		return answer{}, err
	}
	hc := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true, DialContext: (&net.Dialer{Timeout: connect}).DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := hc.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer res.Body.Close()
	var v struct {
		Version             *string
		Players, MaxPlayers int
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&v); err != nil {
		return answer{}, err
	}
	if res.StatusCode != 200 || v.Version == nil {
		return answer{}, errors.New("unexpected status answer")
	}
	name := []rune(plain(*v.Version))
	return answer{string(name[:min(len(name), 100)]), core.Players{Online: v.Players, Max: v.MaxPlayers}}, nil
}

// ---------------------------------------------------------------- console

// send types a command into the console of a Bedrock server. The server
// answers only in its log.
func (o *Ops) send(ctx context.Context, name, command string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// With another group, the system does not let the program open the console.
	_, err := o.engine.Exec(ctx, name, serverUser+":"+serverUser, "send-command", command)
	return err
}

// ask types a command and waits until read finds the answer in the new lines
// of the log.
func (o *Ops) ask(ctx context.Context, name, command string, limit time.Duration, read func(lines []string) bool) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	before, err := o.engine.Lines(ctx, name, 1)
	if err != nil {
		return false, err
	}
	if err := o.send(ctx, name, command); err != nil {
		return false, err
	}
	for {
		select {
		case <-ctx.Done():
			return false, nil
		case <-time.After(o.Poll / 4):
		}
		lines, err := o.engine.Lines(ctx, name, 500)
		if err != nil {
			continue // the time limit ends this
		}
		var after []string
		for _, l := range lines {
			if len(before) == 0 || l.At.After(before[0].At) {
				after = append(after, l.Text)
			}
		}
		if read(after) {
			return true, nil
		}
	}
}

// ---------------------------------------------------------------- backups

// saved finds the list of files after the server's words that they are ready:
// the path in the worlds folder, a colon and the size, separated by commas.
func saved(lines []string) map[string]int64 {
	ready := false
	for _, line := range lines {
		if strings.Contains(line, "Files are now ready to be copied") {
			ready = true
			continue
		}
		if !ready || !strings.Contains(line, "/db/") {
			continue
		}
		out := map[string]int64{}
		for part := range strings.SplitSeq(line, ", ") {
			at := strings.LastIndex(part, ":")
			if at < 0 {
				return nil
			}
			size, err := strconv.ParseInt(strings.TrimSpace(part[at+1:]), 10, 64)
			if err != nil || size < 0 {
				return nil
			}
			name := strings.TrimSpace(part[:at])
			if len(out) == 0 { // the first can follow the time and level of the line
				if from := strings.Index(name, bedrockWorldName+"/"); from > 0 {
					name = name[from:]
				}
			}
			out["worlds/"+name] = size
		}
		return out
	}
	return nil
}

// holdSaves makes a running server keep its files as they are, and returns
// what of them belongs to the backup.
func (o *Ops) holdSaves(ctx context.Context, name string) (*volume.Only, error) {
	failed := core.Failf("command_failed", "The server did not get its world ready to be copied. Try again once it has started, or stop it first")
	if err := o.send(ctx, name, "save hold"); err != nil {
		return nil, errors.Join(ctx.Err(), failed)
	}
	for end := time.Now().Add(5 * time.Minute); time.Now().Before(end); {
		var files map[string]int64
		_, err := o.ask(ctx, name, "save query", 5*time.Second, func(lines []string) bool {
			files = saved(lines)
			return files != nil
		})
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, failed
		}
		if files != nil {
			return &volume.Only{Dir: bedrockWorld + "/db", Sizes: files}, nil
		}
	}
	return nil, failed
}

// ---------------------------------------------------------------- players

type allowed struct {
	fields map[string]json.RawMessage // everything, also what this version does not know
	name   string
	xuid   string
}

// bedrockLists are the files with players. The server itself knows players by
// their Xbox number, the xuid.
type bedrockLists struct {
	allow []allowed
	perms []map[string]any  // permission and xuid
	names map[string]string // by xuid
}

func readBedrockLists(files map[string]string) (l bedrockLists, err error) {
	read := func(name string, to any) {
		if files[name] != "" && err == nil {
			if e := json.Unmarshal([]byte(files[name]), to); e != nil {
				err = fmt.Errorf("%s: %w", name, e)
			}
		}
	}
	var allow []map[string]json.RawMessage
	read(allowlistFile, &allow)
	read(permissionsFile, &l.perms)
	read(namesFile, &l.names)
	if l.names == nil {
		l.names = map[string]string{}
	}
	for _, f := range allow {
		a := allowed{fields: f}
		_ = json.Unmarshal(f["name"], &a.name)
		_ = json.Unmarshal(f["xuid"], &a.xuid)
		if a.xuid != "" && a.name != "" {
			l.names[a.xuid] = a.name
		}
		l.allow = append(l.allow, a)
	}
	return l, err
}

func (l bedrockLists) nameOf(xuid string) string {
	if n := l.names[xuid]; n != "" {
		return n
	}
	return xuid
}

func (o *Ops) bedrockLists(ctx context.Context, r Record) (bedrockLists, error) {
	files, err := o.readTexts(ctx, r.volume(), []string{allowlistFile, permissionsFile, namesFile})
	if err != nil {
		return bedrockLists{}, err
	}
	return readBedrockLists(files)
}

func (o *Ops) bedrockPlayers(ctx context.Context, r Record) (any, error) {
	l, err := o.bedrockLists(ctx, r)
	if err != nil {
		return nil, err
	}
	white, ops := []string{}, []string{}
	for _, a := range l.allow {
		if a.name != "" {
			white = append(white, a.name)
		}
	}
	for _, p := range l.perms {
		if p["permission"] == "operator" {
			ops = append(ops, l.nameOf(fmt.Sprint(p["xuid"])))
		}
	}
	return map[string]any{"whitelist": white, "operators": ops, "bans": []any{}}, nil
}

var joinedRE = regexp.MustCompile(`Player connected: (.+?), xuid: ([0-9]+)`)

// joined returns the numbers of players by their lower case name, from a log.
func joined(lines []engine.Line) map[string]string {
	out := map[string]string{}
	for _, l := range lines {
		if m := joinedRE.FindStringSubmatch(l.Text); m != nil {
			out[strings.ToLower(m[1])] = m[2]
		}
	}
	return out
}

// change makes one change in the lists. seen returns the numbers of players
// that have joined lately.
func (l *bedrockLists) change(c playerChange, seen func() map[string]string) error {
	name := strings.TrimSpace(c.Name)
	here := func(a allowed) bool { return strings.EqualFold(a.name, name) }
	switch c.Action {
	case "whitelist_add":
		if slices.ContainsFunc(l.allow, here) {
			return nil
		}
		// The server adds the number when the player joins.
		text, err := json.Marshal(name)
		if err != nil {
			return err
		}
		l.allow = append(l.allow, allowed{fields: map[string]json.RawMessage{"ignoresPlayerLimit": []byte("false"), "name": text}, name: name})
	case "whitelist_remove":
		if !slices.ContainsFunc(l.allow, here) {
			return errors.New("is not on the allowlist")
		}
		l.allow = slices.DeleteFunc(l.allow, here)
	case "operator_add":
		id := ""
		for x, n := range l.names {
			if strings.EqualFold(n, name) {
				id = x
			}
		}
		if id == "" {
			id = seen()[strings.ToLower(name)]
		}
		if id == "" {
			return errors.New("has to join the server once before they can become an operator, because Bedrock knows its operators only by their Xbox number")
		}
		l.names[id] = name
		l.perms = slices.DeleteFunc(l.perms, func(p map[string]any) bool { return p["xuid"] == id })
		l.perms = append(l.perms, map[string]any{"permission": "operator", "xuid": id})
	case "operator_remove":
		before := len(l.perms)
		l.perms = slices.DeleteFunc(l.perms, func(p map[string]any) bool {
			return p["permission"] == "operator" && strings.EqualFold(l.nameOf(fmt.Sprint(p["xuid"])), name)
		})
		if len(l.perms) == before {
			return errors.New("is not an operator")
		}
	default:
		return errors.New("Bedrock servers have no bans. Turn on the allowlist to choose who can join")
	}
	return nil
}

// edits returns the files with the lists, as far as a change needs them.
func (l bedrockLists) edits(allow, perms bool) (out []edit, err error) {
	add := func(name string, v any) {
		b, e := json.MarshalIndent(v, "", "  ")
		text := string(b) + "\n"
		out, err = append(out, edit{name, &text}), errors.Join(err, e)
	}
	if allow {
		list := []map[string]json.RawMessage{}
		for _, a := range l.allow {
			list = append(list, a.fields)
		}
		add(allowlistFile, list)
	}
	if perms {
		add(permissionsFile, append([]map[string]any{}, l.perms...))
		add(namesFile, l.names)
	}
	return out, err
}

// changeBedrockPlayers changes the files, and tells the server to read them
// again. Its own commands would only answer in the log, and `op` works only
// for players who are online.
func (o *Ops) changeBedrockPlayers(ctx context.Context, r Record, changes []playerChange) error {
	l, err := o.bedrockLists(ctx, r)
	if err != nil {
		return err
	}
	name := containerName(r.ID)
	var log map[string]string
	seen := func() map[string]string {
		if log == nil {
			lines, _ := o.engine.Lines(ctx, name, 20000)
			log = joined(lines)
		}
		return log
	}
	var errs []error
	allow, perms := false, false
	for _, c := range changes {
		if err := l.change(c, seen); err != nil {
			errs = append(errs, fmt.Errorf("%s %w", c.Name, err))
			continue
		}
		allow = allow || strings.HasPrefix(c.Action, "whitelist")
		perms = perms || strings.HasPrefix(c.Action, "operator")
	}
	edits, err := l.edits(allow, perms)
	if err != nil {
		return err
	}
	if err := o.applyEdits(ctx, r.volume(), edits); err != nil {
		return err
	}
	for command, needed := range map[string]bool{"allowlist reload": allow, "permission reload": perms} {
		if needed {
			if err := o.send(ctx, name, command); err != nil {
				errs = append(errs, errors.New("The server takes no commands now. It reads the changed list at its next start"))
			}
		}
	}
	return errors.Join(errs...)
}
