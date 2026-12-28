package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/lobby"

	"github.com/jackc/pgx/v5"
)

// A lobby has portals to the other servers behind its proxy. The plugin for
// them reads the servers from a file. It is written again after each change of
// the proxy's list or of the state of a server, so nothing has to restart.

const (
	lobbyEvery = 3 * time.Second
	// lobbyAgain is how long a file is trusted to be there. Someone may have
	// deleted it.
	lobbyAgain = 10 * time.Minute
	// lobbyPause follows a try that failed. The files of a server are locked
	// during a backup, for example.
	lobbyPause = 15 * time.Second
)

type lobbyServer struct {
	BackendID string  `json:"backend_id"`
	ServerID  *string `json:"server_id"`
	Alias     string  `json:"alias"`
	State     string  `json:"state"`
	Hidden    bool    `json:"hidden"`
	Spot      *int    `json:"spot"`
}

// lobbyServers returns what is behind the proxy of a lobby, in the order in
// which free spots are given away. A server that a job is about to bring back
// counts as starting.
func lobbyServers(ctx context.Context, q db.Querier, lobbyID string) ([]lobbyServer, error) {
	return collect[lobbyServer](ctx, q, `SELECT b.id::text, b.server_id::text, b.alias, CASE
			WHEN b.server_id IS NULL THEN CASE WHEN coalesce(b.online, true) THEN 'online' ELSE 'offline' END
			WHEN h.status <> 'online' THEN 'offline'
			WHEN i.observed_state = 'running' THEN 'online'
			WHEN i.observed_state IN ('creating', 'starting') OR EXISTS (SELECT FROM jobs j WHERE j.instance_id = i.id AND j.state = 'running'
				AND j.type IN ('start', 'restart', 'configure_instance', 'sync_plugins')) THEN 'starting'
			ELSE 'offline' END,
			b.id = ANY (coalesce((SELECT hidden FROM lobbies WHERE server_id = $1), '{}')), NULL::integer
		FROM proxy_backends me JOIN proxy_backends b ON b.proxy_id = me.proxy_id AND b.id <> me.id
		LEFT JOIN instances i ON i.id = b.server_id LEFT JOIN hosts h ON h.id = i.host_id
		WHERE me.server_id = $1 ORDER BY b.default_order NULLS LAST, lower(b.alias)`, lobbyID)
}

// lobbyFile is what the plugin reads.
func lobbyFile(list []lobbyServer) ([]byte, error) {
	servers := []obj{}
	for _, s := range list {
		if !s.Hidden {
			servers = append(servers, obj{"id": s.BackendID, "name": s.Alias, "state": s.State})
		}
	}
	return json.Marshal(obj{"servers": servers})
}

type lobbyView struct {
	State         string        `json:"state"`
	PluginVersion string        `json:"plugin_version"`
	ProxyID       *string       `json:"proxy_id"`
	Servers       []lobbyServer `json:"servers"`
	Spots         *int          `json:"spots"`
	ProxyAnswers  *bool         `json:"proxy_answers"`
}

func (s *Service) lobbyView(ctx context.Context, i instance) (lobbyView, error) {
	v := lobbyView{State: "off", PluginVersion: lobby.Version, ProxyID: i.ProxyID}
	var err error
	if v.Servers, err = lobbyServers(ctx, s.Pool, i.ID); err != nil {
		return v, err
	}
	if v.Servers == nil {
		v.Servers = []lobbyServer{}
	}
	if i.Software != "paper" || i.Version == nil || CompareVersions(*i.Version, lobby.MinecraftVersion) < 0 {
		v.State = "not_supported"
		return v, nil
	}
	lists, err := column[string](ctx, s.Pool, `SELECT list FROM volume_plugins p WHERE volume_id = $1 AND source = $2 AND project_id = $3 AND enabled
		AND (list = 'active' OR (SELECT state FROM plugin_syncs WHERE volume_id = p.volume_id) = 'staged')`, i.VolumeID, lobby.Source, lobby.Project)
	if err != nil {
		return v, err
	}
	switch {
	case slices.Contains(lists, "active"):
		v.State = "on"
	case len(lists) > 0:
		v.State = "waiting"
	}
	if v.State == "on" && i.HostOnline {
		s.readSpots(ctx, i, &v)
	}
	return v, nil
}

// readSpots adds what the plugin says. Without an answer, that stays unknown.
func (s *Service) readSpots(ctx context.Context, i instance, v *lobbyView) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	c, err := s.client(ctx, i.HostID)
	if err != nil {
		return
	}
	var in struct {
		ProxyAnswers *bool `json:"proxy_answers"`
		Spots        []struct {
			Number int     `json:"number"`
			Server *string `json:"server"`
		} `json:"spots"`
	}
	if err := c.Call(ctx, "GET", "/instances/"+i.ID+"/files/content"+query(lobby.StatusFile), nil, &in); err != nil {
		return
	}
	v.Spots, v.ProxyAnswers = new(len(in.Spots)), in.ProxyAnswers
	for _, x := range in.Spots {
		for n := range v.Servers {
			if x.Server != nil && v.Servers[n].BackendID == *x.Server && !v.Servers[n].Hidden {
				v.Servers[n].Spot = &x.Number
			}
		}
	}
}

func (s *Service) getLobby(q *httpapi.Request) (any, error) {
	i, err := javaServer(q.Context(), s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	return s.lobbyView(q.Context(), i)
}

func javaServer(ctx context.Context, q db.Querier, id string) (instance, error) {
	i, err := getInstance(ctx, q, id)
	if err == nil && (i.Kind != "server" || i.Software == "bedrock") {
		err = httpapi.Conflict("wrong_state", "Only Java servers can be a lobby")
	}
	return i, err
}

func (s *Service) updateLobby(q *httpapi.Request) (any, error) {
	var in struct {
		Hidden []string `json:"hidden"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	i, err := javaServer(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	err = s.write(ctx, func(tx pgx.Tx) error {
		// Only what is there now, so that nothing old piles up.
		names, err := column[string](ctx, tx, `WITH wanted AS (SELECT b.id, b.alias FROM proxy_backends me JOIN proxy_backends b ON b.proxy_id = me.proxy_id
				WHERE me.server_id = $1 AND b.id = ANY ($2::uuid[])),
			saved AS (INSERT INTO lobbies (server_id, hidden) SELECT $1, coalesce(array_agg(id), '{}') FROM wanted
				ON CONFLICT (server_id) DO UPDATE SET hidden = excluded.hidden, updated_at = now())
			SELECT alias FROM wanted ORDER BY lower(alias)`, i.ID, in.Hidden)
		if err != nil {
			return err
		}
		if names == nil {
			names = []string{}
		}
		return audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).With("hidden", names).Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	select {
	case s.wakeLobby <- struct{}{}:
	default: // it is awake
	}
	return s.lobbyView(ctx, i)
}

// sentLobby is what a running lobby was last sent.
type sentLobby struct {
	text  string
	after time.Time // when to send it again, even without a change
}

// runLobbies keeps the files of lobbies up to date until ctx ends.
func (s *Service) runLobbies(ctx context.Context) {
	sent := map[string]sentLobby{}
	t := time.NewTicker(lobbyEvery)
	defer t.Stop()
	for {
		if err := s.syncLobbies(ctx, sent); err != nil && ctx.Err() == nil {
			slog.Error("bringing lobbies up to date", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wakeLobby:
		}
	}
}

func (s *Service) syncLobbies(ctx context.Context, sent map[string]sentLobby) error {
	type place struct{ ID, HostID string }
	running, err := collect[place](ctx, s.Pool, `SELECT i.id::text, i.host_id::text FROM instances i JOIN hosts h ON h.id = i.host_id
		JOIN volume_plugins p ON p.volume_id = i.volume_id AND p.list = 'active' AND p.enabled AND p.source = $1 AND p.project_id = $2
		WHERE i.observed_state IN ('running', 'unhealthy') AND i.removed_at IS NULL AND h.status = 'online' AND h.removed_at IS NULL`, lobby.Source, lobby.Project)
	if err != nil {
		return err
	}
	// After a restart, the files can be others, such as those of a backup.
	for id := range sent {
		if !slices.ContainsFunc(running, func(p place) bool { return p.ID == id }) {
			delete(sent, id)
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range running {
		list, err := lobbyServers(ctx, s.Pool, p.ID)
		if err != nil {
			return err
		}
		b, err := lobbyFile(list)
		if err != nil {
			return err
		}
		mu.Lock()
		last := sent[p.ID]
		mu.Unlock()
		text, now := string(b), time.Now()
		// After a failed try, text is empty, and nothing is sent before the pause ends.
		if now.Before(last.after) && (last.text == text || last.text == "") {
			continue
		}
		wg.Go(func() {
			next := sentLobby{text, now.Add(lobbyAgain)}
			if err := s.sendLobby(ctx, p.HostID, p.ID, text); err != nil {
				next = sentLobby{"", now.Add(lobbyPause)}
				var e *agentapi.Error
				if ctx.Err() == nil && !(errors.As(err, &e) && e.Code == "instance_busy") {
					slog.Warn("sending the servers to a lobby", "instance", p.ID, "error", err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			sent[p.ID] = next
		})
	}
	wg.Wait()
	return nil
}

func (s *Service) sendLobby(ctx context.Context, hostID, id, text string) error {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	c, err := s.client(ctx, hostID)
	if err != nil {
		return err
	}
	to := url.Values{"path": {lobby.ServersFile}, "size_bytes": {strconv.Itoa(len(text))}, "replace": {"true"}}
	res, err := c.Send(ctx, "PUT", "/instances/"+id+"/files/content?"+to.Encode(), strings.NewReader(text), http.Header{"Content-Type": {"application/octet-stream"}})
	if err != nil {
		return err
	}
	return res.Body.Close()
}
