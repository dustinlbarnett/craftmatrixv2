package main

import (
	"slices"
	"strings"
	"time"
)

// past has who played on every server before now: a name, how many hours ago
// they came, and for how many minutes they stayed.
var past = []struct {
	name    string
	ago     float64
	minutes int
}{
	{"Alex", 20, 145}, {"Steve", 21.5, 62}, {".Pocket_Sam", 26, 18}, {"Mira", 27, 205}, {"Alex", 45, 90}, {"Mira", 50, 240},
	{"Jonas", 52, 7}, {"Steve", 71, 110}, {"Alex", 95, 180}, {"Mira", 99, 75}, {"Nele", 122, 33}, {"Steve", 200, 95},
	{"Alex", 240, 320}, {"Oskar", 300, 51}, {"Lin", 410, 12}, {"Theo", 480, 64}, {"Ida", 500, 9}, {"Mats", 560, 130}, {"Steve", 600, 44},
}

type played struct {
	name     string
	from, to time.Time
	online   bool
}

// visits returns the newest first. Who is online came an hour ago.
func (m *mock) visits(id string) (out []played) {
	now := time.Now().UTC()
	if p := m.players[id]; p != nil && m.find("instances", id)["state"] == "running" {
		for i, n := range p.Online {
			out = append(out, played{n, now.Add(-time.Hour - time.Duration(i)*17*time.Minute), now, true})
		}
	}
	for _, x := range past {
		from := now.Add(-time.Duration(x.ago * float64(time.Hour)))
		out = append(out, played{x.name, from, from.Add(time.Duration(x.minutes) * time.Minute), false})
	}
	return out
}

func (m *mock) historyHandlers(h map[string]handlerFunc) {
	stamp := func(t time.Time) string { return t.Format(time.RFC3339) }
	read := func(q *req) []played {
		if m.find("instances", q.id())["kind"] == "proxy" {
			stop(400, "invalid_request", "A proxy has no players of its own")
		}
		from, _ := time.Parse(time.RFC3339, q.URL.Query().Get("from"))
		return slices.DeleteFunc(m.visits(q.id()), func(v played) bool { return v.to.Before(from) })
	}
	h["listPlayerHistory"] = func(q *req) any {
		from, _ := time.Parse(time.RFC3339, q.URL.Query().Get("from"))
		first, byName, items := map[string]time.Time{}, map[string]obj{}, []obj{}
		for _, v := range m.visits(q.id()) {
			first[v.name] = v.from // the oldest is last
		}
		for _, v := range read(q) {
			if !strings.Contains(strings.ToLower(v.name), strings.ToLower(q.URL.Query().Get("q"))) {
				continue
			}
			p := byName[v.name]
			if p == nil {
				p = obj{"name": v.name, "online": v.online, "first_seen_at": stamp(first[v.name]), "last_seen_at": stamp(v.to), "visits": 0, "seconds_played": 0}
				byName[v.name], items = p, append(items, p)
			}
			if v.from.Before(from) {
				v.from = from
			}
			p["visits"] = p["visits"].(int) + 1
			p["seconds_played"] = p["seconds_played"].(int) + int(v.to.Sub(v.from).Seconds())
		}
		if q.URL.Query().Get("sort") == "time_played" {
			slices.SortStableFunc(items, func(a, b obj) int { return b["seconds_played"].(int) - a["seconds_played"].(int) })
		}
		out := paged(q, items)
		out["since"] = stamp(time.Now().UTC().AddDate(0, 0, -30))
		return out
	}
	h["listPlayerVisits"] = func(q *req) any {
		items := []obj{}
		to, err := time.Parse(time.RFC3339, q.URL.Query().Get("to"))
		for _, v := range read(q) {
			if n := q.URL.Query().Get("name"); n != "" && n != v.name || err == nil && v.from.After(to) {
				continue
			}
			x := obj{"name": v.name, "joined_at": stamp(v.from), "left_at": stamp(v.to), "seconds": int(v.to.Sub(v.from).Seconds())}
			if v.online {
				x["left_at"] = nil
			}
			items = append(items, x)
		}
		return paged(q, items)
	}
}
