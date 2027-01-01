// Package mocklog invents log lines and usage values for the mocks. The same
// time always gives the same data, so paging and charts behave consistently.
package mocklog

import (
	"compress/gzip"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type obj = map[string]any

const (
	every = 10 * time.Minute // one line each
	kept  = 30 * 24 * time.Hour
)

var texts = []string{"Mock log line", "Alex joined the game", "Saved the game", "Alex left the game", "Can't keep up! Is the server overloaded?"}

func Line(t time.Time) obj {
	n := t.Unix() / int64(every/time.Second)
	return obj{"time": t.UTC().Format(time.RFC3339Nano), "stream": "stdout", "text": "[Server thread/INFO]: " + texts[n%int64(len(texts))]}
}

func Summary() obj {
	now := time.Now().UTC()
	return obj{"first_day": now.Add(-kept).Format(time.DateOnly), "last_day": now.Format(time.DateOnly), "size_bytes": 1 << 20, "gaps": []obj{}}
}

func span(q url.Values) (from, to time.Time) {
	to = time.Now()
	from = to.Add(-kept)
	if t, err := time.Parse(time.RFC3339, q.Get("from")); err == nil && t.After(from) {
		from = t
	}
	if t, err := time.Parse(time.RFC3339, q.Get("to")); err == nil && t.Before(to) {
		to = t
	}
	return
}

// Page answers a request for lines. The cursor is the time of the oldest line sent.
func Page(q url.Values) obj {
	from, to := span(q)
	limit := 500
	if n, err := strconv.Atoi(q.Get("limit")); err == nil {
		limit = n
	}
	at := to.Truncate(every)
	if t, err := time.Parse(time.RFC3339, q.Get("cursor")); err == nil {
		at = t.Add(-every)
	}
	items, find := []obj{}, strings.ToLower(q.Get("q"))
	var next any
	for ; !at.Before(from); at = at.Add(-every) {
		l := Line(at)
		if !strings.Contains(strings.ToLower(l["text"].(string)), find) {
			continue
		}
		if len(items) == limit {
			next = items[limit-1]["time"]
			break
		}
		items = append(items, l)
	}
	slices.Reverse(items)
	return obj{"items": items, "next_cursor": next, "gaps": []obj{}}
}

func Download(w http.ResponseWriter, q url.Values) {
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="logs.txt.gz"`)
	z := gzip.NewWriter(w)
	defer z.Close()
	from, to := span(q)
	for t := from.Truncate(every).Add(every); !t.After(to); t = t.Add(every) {
		l := Line(t)
		fmt.Fprintln(z, l["time"], l["text"])
	}
}

// Usage gives CPU cores and RAM in MB, in a daily wave.
func Usage(t time.Time) (cpu float64, memoryMB int) {
	wave := 1 + math.Sin(float64(t.Unix()%86400)/86400*2*math.Pi)
	return math.Round((0.3+wave)*100) / 100, 1500 + int(800*wave)
}

// TPS gives ticks per second: full speed, except for a slow quarter of an hour
// every four hours.
func TPS(t time.Time) float64 {
	if t.Unix()%(4*3600) < 900 {
		return 12.5
	}
	return 20
}

// Series answers a metrics request in the control plane's format.
func Series(q url.Values, limits obj, diskMB int, ticks bool) obj {
	from, to := span(q)
	if q.Get("from") == "" {
		from = to.Add(-24 * time.Hour)
	}
	limit := 500
	if n, err := strconv.Atoi(q.Get("max_points")); err == nil {
		limit = n
	}
	minutes := max(1, int(math.Ceil(to.Sub(from).Minutes()/float64(limit))))
	step := time.Duration(minutes) * time.Minute
	points := []obj{}
	for t := from.Truncate(step).Add(step); t.Before(to) && len(points) < limit; t = t.Add(step) {
		cpu, memory := Usage(t)
		var tps, low any
		if ticks {
			tps, low = TPS(t), max(TPS(t)-1.5, 0)
		}
		points = append(points, obj{"time": t.UTC().Format(time.RFC3339), "cpu_avg": cpu, "cpu_peak": cpu + 0.4,
			"memory_avg_mb": memory, "memory_peak_mb": memory + 120, "disk_used_mb": diskMB, "tps_avg": tps, "tps_low": low})
	}
	return obj{"step_seconds": int(step.Seconds()), "limits": limits, "points": points}
}

// Answer is what a server says to a command. Bedrock servers answer only in
// their log.
func Answer(software any, command string) obj {
	word, rest, _ := strings.Cut(command, " ")
	switch {
	case software == "bedrock":
		return obj{"output": nil}
	case word == "list":
		return obj{"output": "There are 1 of a max of 20 players online: Alex"}
	case word == "say":
		return obj{"output": ""} // it is only in the log
	case word == "time" && rest != "":
		return obj{"output": "Set the time to 1000"}
	}
	return obj{"output": "Unknown or incomplete command, see below for error\n" + command + "<--[HERE]"}
}
