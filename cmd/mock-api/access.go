package main

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// roleOn is the role that a user has on a server, there or everywhere.
func roleOn(u obj, instance any) int {
	best := rank[u["role"].(string)]
	for _, a := range u["servers"].([]obj) {
		if a["instance_id"] == instance {
			best = max(best, rank[a["role"].(string)])
		}
	}
	return best
}

// servers reads the access to single servers from a request.
func (m *mock) servers(in obj, role any) []obj {
	out := []obj{}
	if list, ok := in["servers"].([]any); ok && role != "admin" {
		for _, a := range list {
			if m.find("instances", a.(obj)["instance_id"].(string))["state"] == "removed" {
				stop(404, "not_found", "There is no such server or proxy")
			}
			out = append(out, a.(obj))
		}
	}
	return out
}

// sees reports whether a user has a role on the servers that an object is about.
func (m *mock) sees(u obj, need int, kind string, o obj) bool {
	if rank[u["role"].(string)] >= need {
		return true
	}
	on := func(id any) bool { return roleOn(u, id) >= need }
	switch kind {
	case "instance":
		return on(o["id"])
	case "job", "backup":
		return on(o["instance_id"])
	case "schedule":
		t := o["target"].(obj)
		return t["type"] == "instance" && on(t["id"])
	case "alert":
		return on(o["subject_id"])
	case "batch":
		return !slices.ContainsFunc(o["jobs"].([]obj), func(j obj) bool { return !on(j["instance_id"]) })
	case "host":
		return slices.ContainsFunc(m.t["instances"], func(i obj) bool { return i["host_id"] == o["id"] && i["state"] != "removed" && on(i["id"]) })
	}
	return false
}

var tableOf = map[string]string{"job": "jobs", "batch": "batches", "backup": "backups", "schedule": "schedules", "host": "hosts"}

// allowed follows x-server-access of the contract.
func (m *mock) allowed(r *http.Request, op *openapi3.Operation, u obj) bool {
	need := rank[fmt.Sprint(op.Extensions["x-min-role"])]
	if rank[u["role"].(string)] >= need {
		return true
	}
	id := ""
	if parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/"); len(parts) > 1 {
		id = parts[1]
	}
	switch access := fmt.Sprint(op.Extensions["x-server-access"]); access {
	case "own":
		return true
	case "any", "list":
		if access == "list" && need == rank["viewer"] {
			return true
		}
		return slices.ContainsFunc(u["servers"].([]obj), func(a obj) bool { return rank[a["role"].(string)] >= need })
	case "instance":
		return roleOn(u, id) >= need
	default:
		for _, o := range m.t[tableOf[access]] {
			if o["id"] == id {
				return m.sees(u, need, access, o)
			}
		}
	}
	return false
}

var listed = map[string]string{"listInstances": "instance", "listLogSets": "instance", "listJobs": "job", "listBackups": "backup", "listSchedules": "schedule", "listHosts": "host", "listAlerts": "alert"}

// limited checks the servers in a request, and takes those that the user may
// not see out of an answer.
func (m *mock) limited(op *openapi3.Operation, next handlerFunc) handlerFunc {
	need := rank[fmt.Sprint(op.Extensions["x-min-role"])]
	return func(q *req) any {
		if q.user == nil || rank[q.user["role"].(string)] >= need {
			return next(q)
		}
		refused := false
		switch q.op {
		case "createSchedule", "replaceSchedule":
			refused = !m.sees(q.user, need, "schedule", q.in)
		case "restoreBackup":
			refused = roleOn(q.user, q.in["instance_id"]) < need
		case "saveInstanceSettings":
			all, config := m.revisions[q.id()], q.in["config"].(obj)
			last := all[len(all)-1]["config"].(obj)
			refused = toInt(config["memory_mb"]) != toInt(last["memory_mb"]) || !reflect.DeepEqual(config["cpu_limit"], last["cpu_limit"])
		}
		if refused {
			stop(403, "forbidden", "Your role does not allow this")
		}
		out := next(q)
		if op.Extensions["x-server-access"] != "list" {
			return out
		}
		answer, _ := out.(obj)
		kept := []obj{}
		if q.op == "listUpdates" {
			for _, o := range answer["instances"].([]obj) {
				if roleOn(q.user, o["instance_id"]) >= need {
					kept = append(kept, o)
				}
			}
			return merge(merge(obj{}, answer), obj{"instances": kept})
		}
		if answer == nil {
			return out // an event stream
		}
		for _, o := range answer["items"].([]obj) {
			if m.sees(q.user, need, listed[q.op], o) {
				kept = append(kept, o)
			}
		}
		return merge(merge(obj{}, answer), obj{"items": kept})
	}
}
