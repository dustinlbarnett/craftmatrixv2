package main

import (
	"slices"
	"strings"
)

// shared is what the lists for all servers mean for one server.
type shared struct {
	missing []any // changes that its files need
	problem any   // why the last try did not work
}

func sharedList(action any) (list string, removes bool) {
	switch action {
	case "whitelist_add", "whitelist_remove":
		return "whitelist", action == "whitelist_remove"
	}
	return "bans", action == "unban"
}

func (m *mock) sharedEntry(list string, name any) obj {
	for _, e := range m.t[list] {
		if strings.EqualFold(e["name"].(string), name.(string)) {
			return e
		}
	}
	return nil
}

// shareAll is what a new server needs.
func (m *mock) shareAll() *shared {
	x := &shared{}
	for list, action := range map[string]string{"whitelist": "whitelist_add", "bans": "ban"} {
		for _, e := range m.t[list] {
			x.missing = append(x.missing, obj{"action": action, "name": e["name"], "reason": e["reason"]})
		}
	}
	return x
}

// share starts a job for each server that can take one and misses something.
// After a problem, it waits for the next change or a person.
func (m *mock) share() {
	for _, inst := range m.t["instances"] {
		id := inst["id"].(string)
		x := m.shared[id]
		if x == nil || len(x.missing) == 0 || x.problem != nil || inst["state"] != "running" || m.find("hosts", inst["host_id"].(string))["status"] != "online" ||
			slices.ContainsFunc(m.t["jobs"], func(j obj) bool { return j["instance_id"] == id && j["finished_at"] == nil }) {
			continue
		}
		changes := x.missing
		j := m.newJob("manage_players", inst, nil, "system", "queued", func() {
			m.players[id].Apply(changes)
			x.missing = x.missing[len(changes):]
		})
		inst["active_job_id"] = j["id"]
		m.publish("instance", inst)
		m.sharing[j["id"].(string)] = x
		go m.runJob(j)
	}
}

func (m *mock) sharedView() obj {
	servers := []obj{}
	for _, i := range m.t["instances"] {
		if i["kind"] != "server" || i["software"] == "bedrock" || i["state"] == "removed" {
			continue
		}
		x, state := m.shared[i["id"].(string)], "synced"
		if x == nil {
			x = &shared{}
		}
		if x.problem != nil {
			state = "failed"
		} else if len(x.missing) > 0 {
			state = "waiting"
		}
		servers = append(servers, obj{"instance_id": i["id"], "name": i["name"], "state": state, "problem": x.problem,
			"running":           i["state"] == "running" && m.find("hosts", i["host_id"].(string))["status"] == "online",
			"whitelist_enabled": i["settings"].(obj)["whitelist_enabled"] == true})
	}
	return obj{"whitelist": m.list("whitelist", nil)["items"], "bans": m.list("bans", nil)["items"], "servers": servers}
}

func (m *mock) sharedHandlers(h map[string]handlerFunc) {
	h["listSharedPlayers"] = func(*req) any { return m.sharedView() }
	h["changeSharedPlayers"] = func(q *req) any {
		made := []any{}
		for _, c := range q.in["changes"].([]any) {
			in := c.(obj)
			list, removes := sharedList(in["action"])
			if e := m.sharedEntry(list, in["name"]); (e != nil) != removes {
				continue
			}
			made = append(made, in)
			if removes {
				m.drop(list, func(e obj) bool { return strings.EqualFold(e["name"].(string), in["name"].(string)) })
			} else {
				m.add(list, obj{"name": in["name"], "reason": in["reason"], "added_by": nameOf(q.user), "added_at": now()})
			}
		}
		if len(made) > 0 {
			for _, i := range m.t["instances"] {
				if id := i["id"].(string); i["kind"] == "server" && i["software"] != "bedrock" && i["state"] != "removed" {
					if m.shared[id] == nil {
						m.shared[id] = &shared{}
					}
					m.shared[id].missing, m.shared[id].problem = append(slices.Clone(m.shared[id].missing), made...), nil
				}
			}
			m.audit("user", q.user, q.op, "", nil, "succeeded")
			m.share()
		}
		return m.sharedView()
	}
}
