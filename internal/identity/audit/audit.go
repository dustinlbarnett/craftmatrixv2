// Package audit writes the audit log. Every module records its changes here,
// with the same transaction as the change itself.
package audit

import (
	"context"
	"net/netip"

	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
)

// Outcomes. Use Accepted when a job continues the work.
const (
	Accepted  = "accepted"
	Succeeded = "succeeded"
	Failed    = "failed"
	Denied    = "denied"
)

// Event is one entry. Details must never hold a secret.
type Event struct {
	ActorType  string // user, schedule or system
	ActorID    string // empty if unknown
	ActorName  string
	IP         netip.Addr
	Action     string // operationId
	TargetType string // such as user, host or instance
	TargetID   string
	TargetName string
	Outcome    string
	JobID      string
	Details    map[string]any
}

// By starts an event for a user's request.
func By(q *httpapi.Request, outcome string) Event {
	e := Event{ActorType: "user", ActorName: "unknown", IP: q.IP, Action: q.Op, Outcome: outcome}
	if q.User != nil {
		e.ActorID, e.ActorName = q.User.ID, q.User.Name
	}
	return e
}

// System starts an event for something the platform did by itself.
func System(action, outcome string) Event {
	return Event{ActorType: "system", ActorName: "system", Action: action, Outcome: outcome}
}

// On sets what the action was applied to.
func (e Event) On(kind, id, name string) Event {
	e.TargetType, e.TargetID, e.TargetName = kind, id, name
	return e
}

// With adds a detail.
func (e Event) With(key string, value any) Event {
	details := map[string]any{key: value}
	for k, v := range e.Details {
		details[k] = v
	}
	e.Details = details
	return e
}

// Write stores the event. Pass the transaction of the change.
func (e Event) Write(ctx context.Context, tx db.Querier) error {
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	var ip *netip.Addr
	if e.IP.IsValid() {
		ip = &e.IP
	}
	_, err := tx.Exec(ctx, `INSERT INTO audit_events
		(actor_type, actor_id, actor_name, source_ip, action, target_type, target_id, target_name, outcome, job_id, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		e.ActorType, null(e.ActorID), e.ActorName, ip, e.Action, null(e.TargetType), null(e.TargetID), null(e.TargetName),
		e.Outcome, null(e.JobID), e.Details)
	return err
}

func null(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
