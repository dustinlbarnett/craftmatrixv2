package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

type playerChange struct {
	Action string  `json:"action"`
	Name   string  `json:"name"`
	Reason *string `json:"reason,omitempty"`
}

const readTimeout = 20 * time.Second

// ask calls the agent of an instance's host for something under
// /instances/{id}. The answer has the same schema in both APIs.
func (s *Service) ask(q *httpapi.Request, method, path string, body any) (instance, json.RawMessage, error) {
	return s.askFor(q, readTimeout, method, path, body, method != "DELETE")
}

// askFor is ask with a time limit. answers is false for a call that has none.
func (s *Service) askFor(q *httpapi.Request, limit time.Duration, method, path string, body any, answers bool) (instance, json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(q.Context(), limit)
	defer cancel()
	i, c, err := s.agentOf(ctx, q)
	if err != nil {
		return i, nil, err
	}
	var out json.RawMessage
	var into any
	if answers {
		into = &out
	}
	err = c.Call(ctx, method, "/instances/"+i.ID+path, body, into)
	return i, out, agentError(err)
}

// agentOf returns the instance of a request and the agent of its host.
func (s *Service) agentOf(ctx context.Context, q *httpapi.Request) (instance, *agentapi.Client, error) {
	i, err := getInstance(ctx, s.Pool, q.ID())
	if err != nil {
		return i, nil, err
	}
	c, err := s.client(ctx, i.HostID)
	return i, c, err
}

// AgentError is for modules that call the file operations of an agent.
func AgentError(err error) error { return agentError(err) }

// agentError turns a refusal by the agent into one of the API.
func agentError(err error) error {
	var e *agentapi.Error
	if err == nil {
		return nil
	}
	if !errors.As(err, &e) {
		return httpapi.Fail(502, "agent_unreachable", "The host did not answer. Try again in a moment")
	}
	switch e.Code {
	case "not_found":
		// Agents from before the file manager say this about the whole path.
		if e.Message == "The agent has no such function" {
			return httpapi.Conflict("agent_outdated", "The agent on this host is too old for this. Update it on the host's page")
		}
		return httpapi.Fail(404, "not_found", e.Message)
	case "stale_file":
		return httpapi.Conflict("stale_revision", "The file has changed since you opened it")
	case "file_not_allowed":
		return httpapi.Fail(403, "file_not_allowed", e.Message)
	case "file_exists":
		return httpapi.Conflict("name_taken", e.Message)
	case "not_enough_disk":
		return httpapi.Conflict("insufficient_capacity", e.Message)
	case "too_large":
		return httpapi.Fail(413, "too_large", "The file is too large")
	case "instance_busy":
		return httpapi.Conflict("instance_busy", "Another job is running")
	case "invalid_request":
		return httpapi.Invalid(e.Message)
	case "not_running", "command_failed":
		return httpapi.Conflict("wrong_state", e.Message)
	case "archive_invalid":
		return httpapi.Conflict("archive_invalid", e.Message)
	}
	return err
}

func (s *Service) listPlayers(q *httpapi.Request) (any, error) {
	i, err := getInstance(q.Context(), s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if i.Kind != "server" {
		return nil, httpapi.Conflict("wrong_state", "Only servers have player lists")
	}
	_, out, err := s.ask(q, "GET", "/players", nil)
	return out, err
}

func (s *Service) changePlayers(q *httpapi.Request) (any, error) {
	var in struct {
		Changes []playerChange `json:"changes"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	return s.startJob(q, func(tx pgx.Tx, i instance) (n jobs.NewJob, err error) {
		if i.Kind != "server" || i.State != "running" {
			return n, httpapi.Conflict("wrong_state", "The player lists can only be changed while the server is running")
		}
		for _, c := range in.Changes {
			if err := checkPlayer(i.Software, c); err != nil {
				return n, err
			}
		}
		if i.Software == "bedrock" { // the shared lists have Java players
			return jobs.NewJob{Type: "manage_players", Params: params{Changes: in.Changes}}, nil
		}
		if err := refuseShared(q.Context(), tx, in.Changes); err != nil {
			return n, err
		}
		return jobs.NewJob{Type: "manage_players", Params: params{Changes: in.Changes}}, nil
	})
}

// running refuses what only works while a server runs.
func (s *Service) running(q *httpapi.Request) error {
	i, err := getInstance(q.Context(), s.Pool, q.ID())
	if err == nil && (i.Kind != "server" || i.State == "stopped" || i.State == "removed") {
		err = httpapi.Conflict("wrong_state", "This only works for a server that is running")
	}
	return err
}

func (s *Service) listOnlinePlayers(q *httpapi.Request) (any, error) {
	if err := s.running(q); err != nil {
		return nil, err
	}
	_, out, err := s.ask(q, "GET", "/online-players", nil)
	return out, err
}

func (s *Service) kickPlayer(q *httpapi.Request) (any, error) {
	var in struct {
		Name   string `json:"name"`
		Reason string `json:"reason,omitempty"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	if err := s.running(q); err != nil {
		return nil, err
	}
	i, _, err := s.askFor(q, readTimeout, "POST", "/kick", in, false)
	if err != nil {
		return nil, err
	}
	e := audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).With("player", in.Name)
	if in.Reason != "" {
		e = e.With("reason", in.Reason)
	}
	return nil, e.Write(context.WithoutCancel(q.Context()), s.Pool)
}

func (s *Service) listConfigFiles(q *httpapi.Request) (any, error) {
	_, out, err := s.ask(q, "GET", "/config-files", nil)
	return out, err
}

// checkPath refuses what is not a plain path. The agent checks the real path,
// but nothing that looks wrong needs to be sent.
func checkPath(name string) error {
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\\x00") {
			return httpapi.Fail(403, "file_not_allowed", "This is not a path inside the server's data")
		}
	}
	return nil
}

// filePath builds the agent's path for one text file.
func filePath(q *httpapi.Request) (name, path string, err error) {
	if p := q.Query("path"); p != nil {
		name = *p
	}
	if err := checkPath(name); err != nil {
		return name, "", err
	}
	v := url.Values{"path": {name}}
	if version := q.Query("version"); version != nil {
		v.Set("version", *version)
	}
	return name, "/config-files/content?" + v.Encode(), nil
}

func (s *Service) readConfigFile(q *httpapi.Request) (any, error) {
	_, path, err := filePath(q)
	if err != nil {
		return nil, err
	}
	_, out, err := s.ask(q, "GET", path, nil)
	return out, err
}

func (s *Service) saveConfigFile(q *httpapi.Request) (any, error) {
	var in struct {
		BasedOn string `json:"based_on"`
		Content string `json:"content"`
		// Agents from before the file manager refuse a field they do not know.
		When string `json:"when,omitempty"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	if in.When == "restart" {
		in.When = ""
	}
	return s.changeFile(q, "PUT", in)
}

func (s *Service) discardConfigFile(q *httpapi.Request) (any, error) {
	return s.changeFile(q, "DELETE", nil)
}

func (s *Service) changeFile(q *httpapi.Request, method string, body any) (any, error) {
	name, path, err := filePath(q)
	if err != nil {
		return nil, err
	}
	i, out, err := s.ask(q, method, path, body)
	if err != nil {
		return nil, err
	}
	// The host has it by now, so it is recorded even if the browser is gone.
	return out, audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).With("path", name).Write(context.WithoutCancel(q.Context()), s.Pool)
}
