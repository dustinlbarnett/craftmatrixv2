package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Operation is one action as the control plane sees it.
type Operation struct {
	ID         string         `json:"id"`
	Action     string         `json:"action"`
	InstanceID *string        `json:"instance_id"`
	State      string         `json:"state"` // running, succeeded or failed
	Revision   int            `json:"revision"`
	Progress   int            `json:"progress"`
	Steps      []Step         `json:"steps"`
	Error      *OpError       `json:"error"`
	Result     map[string]any `json:"result"`
	StartedAt  time.Time      `json:"started_at"`
	FinishedAt *time.Time     `json:"finished_at"`
}

type Step struct {
	Name    string  `json:"name"`
	State   string  `json:"state"` // pending, running, succeeded, failed or skipped
	Message *string `json:"message"`
}

// OpError is why an operation failed. Code is an OperationErrorCode of the contract.
type OpError struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	LogTail []string `json:"log_tail"`
}

func (e *OpError) Error() string { return e.Code + ": " + e.Message }

// Failf makes an operation fail with a code from the contract.
func Failf(code, format string, a ...any) *OpError {
	return &OpError{Code: code, Message: fmt.Sprintf(format, a...)}
}

// RequestError refuses a request. Code is an Error code of the contract.
type RequestError struct {
	Status  int
	Code    string
	Message string
}

func (e *RequestError) Error() string { return e.Code + ": " + e.Message }

func Refusef(status int, code, format string, a ...any) *RequestError {
	return &RequestError{status, code, fmt.Sprintf(format, a...)}
}

// Plan is an accepted action: its steps, and the function that performs them.
type Plan struct {
	InstanceID string // empty when the action is not about an instance
	Action     string
	Steps      []string
	Skip       []string // steps that this run leaves out, still listed
	Run        func(context.Context, *Progress) (result map[string]any, err error)
}

// Progress lets a running action report its steps.
type Progress struct {
	store *Operations
	entry *opEntry
}

// Step runs f as the named step. The text f returns is shown to the person. A
// step that the plan skips returns nil without running f.
func (p *Progress) Step(name string, f func() (string, error)) error {
	i := slices.IndexFunc(p.entry.view.Steps, func(s Step) bool { return s.Name == name })
	if i < 0 {
		return fmt.Errorf("step %q is not part of this plan", name)
	}
	if p.Skipped(name) {
		return nil
	}
	p.store.update(p.entry, func(o *Operation) { o.Steps[i].State = "running" })
	msg, err := f()
	p.store.update(p.entry, func(o *Operation) {
		o.Steps[i].State = "succeeded"
		if msg != "" {
			o.Steps[i].Message = &msg
		}
		if err != nil {
			o.Steps[i].State = "failed"
			text := err.Error()
			if e := (*OpError)(nil); errors.As(err, &e) {
				text = e.Message
			}
			o.Steps[i].Message = &text
			return
		}
		done := 0
		for _, s := range o.Steps {
			if s.State == "succeeded" || s.State == "skipped" {
				done++
			}
		}
		o.Progress = min(99, done*100/len(o.Steps))
	})
	return err
}

// Note replaces the text of a step while it runs or after it.
func (p *Progress) Note(name, text string) {
	p.store.update(p.entry, func(o *Operation) {
		for i := range o.Steps {
			if o.Steps[i].Name == name {
				o.Steps[i].Message = &text
			}
		}
	})
}

func (p *Progress) Skipped(name string) bool {
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	return slices.ContainsFunc(p.entry.view.Steps, func(s Step) bool { return s.Name == name && s.State == "skipped" })
}

type opEntry struct {
	request []byte // compact JSON with sorted keys
	view    Operation
	changed chan struct{} // closed at each change
}

type storedOp struct {
	Request   json.RawMessage `json:"request"`
	Operation Operation       `json:"operation"`
}

// Operations runs actions and keeps their results on disk until the control
// plane has stored them.
type Operations struct {
	dir  string
	mu   sync.Mutex
	ops  map[string]*opEntry
	wg   sync.WaitGroup
	held bool // an update is about to restart the agent
}

const keepResults = 7 * 24 * time.Hour

// OpenOperations loads the operations kept in dir. Those that were running
// when the agent stopped become failed.
func OpenOperations(dir string) (*Operations, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Operations{dir: dir, ops: map[string]*opEntry{}}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		var in storedOp
		b, err := os.ReadFile(f)
		if err == nil {
			err = json.Unmarshal(b, &in)
		}
		if err != nil || in.Operation.ID == "" {
			slog.Error("an operation record cannot be read, so it is ignored", "file", f, "error", err)
			continue
		}
		e := &opEntry{request: in.Request, view: in.Operation, changed: make(chan struct{})}
		s.ops[e.view.ID] = e
		if e.view.State == "running" {
			s.finish(e, nil, Failf("agent_restarted", "The agent restarted during this operation, so it did not finish"))
		}
	}
	return s, nil
}

// canonical makes two equal requests byte for byte equal.
func canonical(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// Start accepts an operation. plan is called only for a new id, and refuses
// the request by returning an error. created is false for a known id.
func (s *Operations) Start(ctx context.Context, id string, raw []byte, plan func() (*Plan, error)) (view Operation, created bool, err error) {
	req, err := canonical(raw)
	if err != nil {
		return view, false, Refusef(400, "invalid_request", "%v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if old := s.ops[id]; old != nil {
		if !bytes.Equal(old.request, req) {
			return view, false, Refusef(409, "operation_mismatch", "This id was used for a different request")
		}
		return old.view.clone(), false, nil
	}
	if s.held {
		return view, false, Refusef(409, "instance_busy", "The agent on this host is being updated. Try again in a minute")
	}
	// The busy check needs only the instance, and must come before the plan,
	// which looks at the state that a running operation is changing.
	var target struct {
		InstanceID string `json:"instance_id"`
	}
	json.Unmarshal(req, &target)
	if target.InstanceID != "" && s.busy(target.InstanceID) {
		return view, false, Refusef(409, "instance_busy", "Another operation is running on this instance")
	}
	p, err := plan()
	if err != nil {
		return view, false, err
	}
	e := &opEntry{request: req, changed: make(chan struct{}), view: Operation{
		ID: id, Action: p.Action, State: "running", Revision: 1, StartedAt: time.Now().UTC(), Steps: []Step{}}}
	if p.InstanceID != "" {
		e.view.InstanceID = &p.InstanceID
	}
	for _, n := range p.Steps {
		st := Step{Name: n, State: "pending"}
		if slices.Contains(p.Skip, n) {
			st.State = "skipped"
		}
		e.view.Steps = append(e.view.Steps, st)
	}
	if err := s.save(e); err != nil {
		return view, false, fmt.Errorf("could not record the operation: %w", err)
	}
	s.ops[id] = e
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		result, err := s.run(ctx, p, e)
		s.mu.Lock()
		defer s.mu.Unlock()
		if ctx.Err() != nil && err != nil {
			err = Failf("agent_restarted", "The agent stopped during this operation, so it did not finish")
		}
		s.finish(e, result, err)
	}()
	return e.view.clone(), true, nil
}

func (s *Operations) run(ctx context.Context, p *Plan, e *opEntry) (result map[string]any, err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("operation panicked", "id", e.view.ID, "panic", r)
			err = Failf("internal", "The agent hit an internal error: %v", r)
		}
	}()
	return p.Run(ctx, &Progress{s, e})
}

func (s *Operations) finish(e *opEntry, result map[string]any, err error) {
	now := time.Now().UTC()
	o := &e.view
	o.FinishedAt, o.State, o.Progress = &now, "succeeded", 100
	o.Result = result
	if o.Result == nil {
		o.Result = map[string]any{}
	}
	if err != nil {
		o.State, o.Result = "failed", nil
		if !errors.As(err, &o.Error) {
			o.Error = Failf("internal", "%v", err)
		}
		if o.Error.LogTail == nil {
			o.Error.LogTail = []string{}
		}
		slog.Warn("operation failed", "id", o.ID, "action", o.Action, "code", o.Error.Code, "error", o.Error.Message)
	} else {
		slog.Info("operation succeeded", "id", o.ID, "action", o.Action)
	}
	for i := range o.Steps {
		switch o.Steps[i].State {
		case "running":
			o.Steps[i].State = "failed"
		case "pending":
			o.Steps[i].State = "skipped"
		}
	}
	s.touch(e)
}

func (s *Operations) update(e *opEntry, f func(*Operation)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&e.view)
	s.touch(e)
}

// touch raises the revision, saves and wakes everyone who waits.
func (s *Operations) touch(e *opEntry) {
	e.view.Revision++
	if err := s.save(e); err != nil {
		slog.Error("could not save an operation", "id", e.view.ID, "error", err)
	}
	close(e.changed)
	e.changed = make(chan struct{})
}

func (s *Operations) path(id string) string { return filepath.Join(s.dir, id+".json") }

func (s *Operations) save(e *opEntry) error {
	return WriteJSONFile(s.path(e.view.ID), storedOp{e.request, e.view})
}

func (s *Operations) busy(instance string) bool {
	for _, e := range s.ops {
		if e.view.State == "running" && e.view.InstanceID != nil && *e.view.InstanceID == instance {
			return true
		}
	}
	return false
}

// Hold refuses new operations until Release, unless one is running now.
func (s *Operations) Hold() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.ops {
		if e.view.State == "running" {
			return Refusef(409, "operation_running", "An operation is running on this host. Try again when it is done")
		}
	}
	s.held = true
	return nil
}

func (s *Operations) Release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held = false
}

// Busy reports whether an operation is running on the instance.
func (s *Operations) Busy(instance string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy(instance)
}

func (s *Operations) expire() {
	for id, e := range s.ops {
		if e.view.FinishedAt != nil && time.Since(*e.view.FinishedAt) > keepResults {
			s.forget(id)
		}
	}
}

func (s *Operations) forget(id string) error {
	if err := os.Remove(s.path(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	delete(s.ops, id)
	return nil
}

func (s *Operations) List() []Operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	out := []Operation{}
	for _, e := range s.ops {
		out = append(out, e.view.clone())
	}
	slices.SortFunc(out, func(a, b Operation) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Get returns an operation, waiting up to wait for a revision above after.
func (s *Operations) Get(ctx context.Context, id string, after int, wait time.Duration) (Operation, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for last := false; ; {
		s.mu.Lock()
		e := s.ops[id]
		if e == nil {
			s.mu.Unlock()
			return Operation{}, Refusef(404, "not_found", "Unknown operation")
		}
		view, changed := e.view.clone(), e.changed
		s.mu.Unlock()
		if view.Revision > after || last || wait <= 0 {
			return view, nil
		}
		select {
		case <-changed:
		case <-timer.C:
			last = true
		case <-ctx.Done():
			return view, ctx.Err()
		}
	}
}

func (s *Operations) Acknowledge(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ops[id]
	if e == nil {
		return Refusef(404, "not_found", "Unknown operation")
	}
	if e.view.State == "running" {
		return Refusef(409, "operation_running", "The operation has not finished")
	}
	return s.forget(id)
}

// Wait returns when no operation runs any more.
func (s *Operations) Wait() { s.wg.Wait() }

func (o Operation) clone() Operation {
	o.Steps = slices.Clone(o.Steps)
	return o
}
