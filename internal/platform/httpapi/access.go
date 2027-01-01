package httpapi

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// The values of x-server-access that are not about an object with the {id} of
// the path. The contract explains all of them.
const (
	accessNone     = "none"
	accessInstance = "instance"
	accessAny      = "any"
	accessList     = "list"
	accessOwn      = "own"
)

// scoped are the kinds of objects that need a Scope.
var scoped = []string{"job", "batch", "backup", "schedule", "host"}

// Scope reports whether an object belongs to these servers, so that somebody
// with a role on them may use it.
type Scope func(ctx context.Context, id string, servers []string) (bool, error)

// Scopes sets how to find the servers of a module's objects. Without the one
// of its kind, an object is only for people with a role for every server.
func (s *Server) Scopes(list map[string]Scope) {
	for kind, f := range list {
		if s.scopes[kind] != nil || !slices.Contains(scoped, kind) {
			panic("not a new scope: " + kind)
		}
		s.scopes[kind] = f
	}
}

// On reports whether the user has a role on a server or proxy, there or
// everywhere.
func (u *User) On(instanceID, needed string) bool {
	return Allows(u.Role, needed) || Allows(u.Servers[strings.ToLower(instanceID)], needed)
}

// on returns the single servers where the user has a role. It is never nil.
func (u *User) on(needed string) []string {
	list := []string{}
	for id, role := range u.Servers {
		if Allows(role, needed) {
			list = append(list, id)
		}
	}
	slices.Sort(list)
	return list
}

// Forbidden is for what the role of the user does not allow.
func Forbidden() *Error { return Fail(403, "forbidden", "Your role does not allow this") }

// Servers returns the servers that the answer of a list may be about, or nil
// for no limit. Every operation with the access `list` has to call it.
func (q *Request) Servers() []string {
	q.filtered = true
	if Allows(q.User.Role, q.need) {
		return nil
	}
	return q.User.on(q.need)
}

var errUnfiltered = errors.New("the handler did not ask which servers the user may see")

// unfiltered reports a list that would show too much.
func (q *Request) unfiltered() bool { return q.restricted && !q.filtered }

// allowed decides whether the user has the role that an operation needs,
// either everywhere or on the servers that the request is about.
func (s *Server) allowed(q *Request, access string) (bool, error) {
	if Allows(q.User.Role, q.need) {
		return true, nil
	}
	switch access {
	case accessOwn:
		return true, nil
	case accessList:
		q.restricted = true
		// Someone who waits for their first server gets empty lists.
		return q.need == "viewer" || len(q.User.on(q.need)) > 0, nil
	case accessAny:
		return len(q.User.on(q.need)) > 0, nil
	case accessInstance:
		return q.User.On(q.ID(), q.need), nil
	}
	find, servers := s.scopes[access], q.User.on(q.need)
	if find == nil || len(servers) == 0 || !IsUUID(q.ID()) {
		return false, nil
	}
	return find(q.Context(), q.ID(), servers)
}
