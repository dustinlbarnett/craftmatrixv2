// Package imports is the control plane side of module M6. It passes uploads on
// to the hosts and turns inspected files into instances. See README.md.
package imports

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	maxWorld  = 4 << 30
	maxServer = 20 << 30
	// lifetime of an import that nothing happens to.
	lifetime = 24 * time.Hour
)

// Agents finds the connection to a host. *hosts.Service implements it.
type Agents interface {
	Client(ctx context.Context, hostID string) (*agentapi.Client, error)
}

type Config struct {
	Pool   *pgxpool.Pool
	Hub    *events.Hub
	Agents Agents
	// Deployer creates the instance. Without one, deployImport is not offered.
	Deployer Deployer
	// Worlds may be nil. Then nothing can be imported from CurseForge.
	Worlds Worlds

	// AgentOutdated reports whether an agent version is older than this control
	// plane. Nil counts every agent as current.
	AgentOutdated func(version *string) bool

	PollEvery time.Duration // how often running inspections are checked, default 2 seconds
	Quiet     time.Duration // how long a browser may pause in an upload, default 1 minute
}

type Service struct {
	Config
	wake chan struct{}

	mu       sync.Mutex
	fetching map[string]context.CancelFunc // by import
	work     sync.WaitGroup                // the same downloads
}

func New(c Config) *Service {
	if c.PollEvery == 0 {
		c.PollEvery = 2 * time.Second
	}
	if c.Quiet == 0 {
		c.Quiet = time.Minute
	}
	s := &Service{Config: c, wake: make(chan struct{}, 1), fetching: map[string]context.CancelFunc{}}
	c.Hub.Register("import", "admin", func(ctx context.Context, id string) (any, error) {
		r, err := get(ctx, c.Pool, id, "")
		if e := (*httpapi.Error)(nil); errors.As(err, &e) {
			return nil, nil
		}
		return r, err
	})
	return s
}

func (s *Service) Handlers() map[string]httpapi.Handler {
	h := map[string]httpapi.Handler{
		"listImports":      s.list,
		"createImport":     s.create,
		"getImport":        func(q *httpapi.Request) (any, error) { return get(q.Context(), s.Pool, q.ID(), "") },
		"cancelImport":     s.cancel,
		"listImportFolder": s.folder,
	}
	if s.Deployer != nil {
		h["deployImport"] = s.deploy
		h["replaceWorld"] = s.replaceWorld
	}
	return h
}

func (s *Service) Streams() map[string]httpapi.Stream {
	return map[string]httpapi.Stream{"getUploadOffset": s.offset, "uploadChunk": s.chunk}
}

// row is an import, with the JSON of the contract.
type row struct {
	ID         string          `json:"id"`
	HostID     string          `json:"host_id"`
	Content    string          `json:"content"`
	Source     string          `json:"source"`
	Filename   string          `json:"filename"`
	Size       *int64          `json:"size_bytes"`
	Received   int64           `json:"received_bytes"`
	State      string          `json:"state"`
	UploadURL  *string         `json:"upload_url"`
	Inspection json.RawMessage `json:"inspection"`
	Error      *problem        `json:"error"`
	InstanceID *string         `json:"instance_id"`
	CreatedAt  time.Time       `json:"created_at"`
	ExpiresAt  time.Time       `json:"expires_at"`

	projectID, versionID *string // on CurseForge
}

type problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

const columns = `SELECT id, host_id, content, source, filename, size_bytes, received_bytes, state, inspection, error_code, error_message, instance_id, created_at, expires_at, project_id, version_id FROM imports `

func scan(r pgx.CollectableRow) (*row, error) {
	var i row
	var code, message *string
	err := r.Scan(&i.ID, &i.HostID, &i.Content, &i.Source, &i.Filename, &i.Size, &i.Received, &i.State, &i.Inspection, &code, &message,
		&i.InstanceID, &i.CreatedAt, &i.ExpiresAt, &i.projectID, &i.versionID)
	if i.Source == "upload" {
		u := "/api/v1/uploads/" + i.ID
		i.UploadURL = &u
	}
	if code != nil {
		i.Error = &problem{Code: *code}
		if message != nil {
			i.Error.Message = *message
		}
	}
	i.CreatedAt, i.ExpiresAt = i.CreatedAt.UTC(), i.ExpiresAt.UTC()
	return &i, err
}

func query(ctx context.Context, q db.Querier, where string, args ...any) ([]*row, error) {
	rows, err := q.Query(ctx, columns+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scan)
}

func get(ctx context.Context, q db.Querier, id, lock string) (*row, error) {
	found, err := query(ctx, q, `WHERE id = $1 `+lock, id)
	if err == nil && len(found) == 0 {
		err = httpapi.NotFound("import")
	}
	if err != nil {
		return nil, err
	}
	return found[0], nil
}

func (s *Service) list(q *httpapi.Request) (any, error) {
	items, err := query(q.Context(), s.Pool, `WHERE state NOT IN ('consumed', 'expired') ORDER BY created_at DESC, id`)
	if items == nil {
		items = []*row{}
	}
	return map[string]any{"items": items}, err
}

// agentError turns a failure of a call to the agent into one for the user.
func agentError(err error) error {
	var e *agentapi.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agentapi.ErrNotSent):
		return httpapi.Conflict("host_offline", "The host is not reachable")
	case !errors.As(err, &e):
		return httpapi.Fail(http.StatusBadGateway, "agent_unreachable", "The connection to the host was lost. Try again")
	}
	switch e.Code {
	case "not_enough_disk":
		return httpapi.Conflict("insufficient_capacity", e.Message)
	case "not_found", "offset_mismatch", "too_large", "invalid_request":
		return httpapi.Fail(e.Status, e.Code, e.Message)
	case "operation_running":
		return httpapi.Conflict("conflict", e.Message)
	}
	slog.Error("the agent refused an import request", "error", err)
	return httpapi.Fail(http.StatusBadGateway, "internal", "The host could not do this: "+e.Message)
}

func (s *Service) agent(ctx context.Context, hostID string) (*agentapi.Client, error) {
	var status string
	err := s.Pool.QueryRow(ctx, `SELECT status FROM hosts WHERE id = $1 AND removed_at IS NULL`, hostID).Scan(&status)
	if db.NotFound(err) {
		return nil, httpapi.NotFound("host")
	}
	if err != nil {
		return nil, err
	}
	if status != "online" {
		return nil, httpapi.Conflict("host_offline", "The host is not reachable")
	}
	return s.Agents.Client(ctx, hostID)
}

// call is a short request to a host.
func (s *Service) call(ctx context.Context, hostID, method, path string, in, out any) error {
	c, err := s.agent(ctx, hostID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return agentError(c.Call(ctx, method, path, in, out))
}

func (s *Service) folder(q *httpapi.Request) (any, error) {
	var out json.RawMessage
	return &out, s.call(q.Context(), q.ID(), "GET", "/import-folder", nil, &out)
}

func hasCode(err error, code string) bool {
	e := (*httpapi.Error)(nil)
	return errors.As(err, &e) && e.Code == code
}

// changed announces a committed change and looks for work at once.
func (s *Service) changed(id string) {
	s.Hub.Changed("import", id)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
