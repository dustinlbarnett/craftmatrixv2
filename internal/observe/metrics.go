package observe

import (
	"context"
	"math"
	"net/url"
	"strconv"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

const (
	// buffered is how far back the agents keep samples.
	buffered   = 24 * time.Hour
	samplePage = 5000
)

type sample struct {
	Time     time.Time `json:"time"`
	Instance *string   `json:"instance_id"`
	CPU      float64   `json:"cpu_cores"`
	Memory   int64     `json:"memory_mb"`
	Disk     *int64    `json:"disk_used_mb"`
	TPS      *float64  `json:"tps"` // missing from older agents
}

// collect stores all samples that are new since the last time. A minute may
// not have been complete then, so the last one is read and written again.
func (s *Service) collect(ctx context.Context, c *agentapi.Client, hostID string) error {
	var last *time.Time
	// A host whose clock was ahead must not stop its own history.
	if err := s.Pool.QueryRow(ctx, `SELECT max(minute) FROM metric_samples WHERE host_id = $1 AND minute BETWEEN now() - $2::interval AND now()`,
		hostID, buffered).Scan(&last); err != nil {
		return err
	}
	after := time.Now().Add(-buffered)
	if last != nil {
		after = last.Add(-time.Millisecond)
	}
	for {
		var page struct {
			Items []sample `json:"items"`
			More  bool     `json:"more"`
		}
		call, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := c.Call(call, "GET", "/metrics?after="+url.QueryEscape(after.UTC().Format(time.RFC3339Nano))+"&limit="+strconv.Itoa(samplePage), nil, &page)
		cancel()
		if err != nil || len(page.Items) == 0 {
			return err
		}
		items := page.Items
		end := items[len(items)-1].Time
		if page.More {
			// The page can end in the middle of a minute. Leave that one for the
			// next page, unless there is no other.
			cut := end.Truncate(time.Minute)
			n := len(items)
			for n > 0 && !items[n-1].Time.Before(cut) {
				n--
			}
			if n > 0 {
				items, end = items[:n], cut.Add(-time.Millisecond)
			}
		}
		if err := s.store(ctx, hostID, items); err != nil {
			return err
		}
		if !page.More || !end.After(after) {
			return nil
		}
		after = end
	}
}

type minuteKey struct {
	minute   time.Time
	instance string // "" for the host
}

type minute struct {
	n                 int
	cpu, cpuPeak      float64
	memory, memoryMax int64
	disk              *int64
	ticked            int // samples with a TPS
	tps, tpsLow       float64
}

// store writes whole minutes.
func (s *Service) store(ctx context.Context, hostID string, items []sample) error {
	oldest, newest := time.Now().Add(-buffered-2*time.Hour), time.Now().Add(24*time.Hour)
	sums := map[minuteKey]*minute{}
	days := map[string]time.Time{}
	for _, x := range items {
		if x.Time.Before(oldest) || x.Time.After(newest) || x.CPU < 0 || x.Memory < 0 {
			continue // a host with a wrong clock
		}
		k := minuteKey{minute: x.Time.UTC().Truncate(time.Minute)}
		if x.Instance != nil {
			k.instance = *x.Instance
		}
		days[k.minute.Format(time.DateOnly)] = k.minute
		m := sums[k]
		if m == nil {
			m = &minute{}
			sums[k] = m
		}
		m.n++
		m.cpu += x.CPU
		m.cpuPeak = max(m.cpuPeak, x.CPU)
		m.memory += x.Memory
		m.memoryMax = max(m.memoryMax, x.Memory)
		if x.Disk != nil {
			m.disk = x.Disk
		}
		if x.TPS != nil && *x.TPS >= 0 && *x.TPS <= 20 {
			if m.ticked == 0 || *x.TPS < m.tpsLow {
				m.tpsLow = *x.TPS
			}
			m.ticked++
			m.tps += *x.TPS
		}
	}
	if len(sums) == 0 {
		return nil
	}
	for _, d := range days {
		if err := s.prepare(ctx, d); err != nil {
			return err
		}
	}
	n := len(sums)
	minutes, ids := make([]time.Time, 0, n), make([]*string, 0, n)
	cpu, cpuPeak := make([]float64, 0, n), make([]float64, 0, n)
	memory, memoryPeak, disk := make([]int64, 0, n), make([]int64, 0, n), make([]*int64, 0, n)
	tps, tpsLow := make([]*float64, 0, n), make([]*float64, 0, n)
	for k, m := range sums {
		id := &k.instance
		if k.instance == "" {
			id = nil
		}
		avg := m.cpu / float64(m.n)
		minutes, ids = append(minutes, k.minute), append(ids, id)
		cpu, cpuPeak = append(cpu, avg), append(cpuPeak, max(avg, m.cpuPeak))
		memory, memoryPeak, disk = append(memory, m.memory/int64(m.n)), append(memoryPeak, m.memoryMax), append(disk, m.disk)
		var speed, low *float64
		if m.ticked > 0 {
			speed, low = new(max(m.tps/float64(m.ticked), m.tpsLow)), &m.tpsLow
		}
		tps, tpsLow = append(tps, speed), append(tpsLow, low)
	}
	var changed []string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Samples of an instance that we do not know of are left out.
		rows, err := tx.Query(ctx, `INSERT INTO metric_samples (minute, host_id, instance_id, cpu_avg, cpu_peak, memory_avg_mb, memory_peak_mb, disk_used_mb, tps_avg, tps_low)
			SELECT r.minute, $1, r.instance, r.cpu, r.cpu_peak, r.memory, r.memory_peak, r.disk, r.tps, r.tps_low
			FROM unnest($2::timestamptz[], $3::uuid[], $4::float8[], $5::float8[], $6::bigint[], $7::bigint[], $8::bigint[], $9::float8[], $10::float8[])
				AS r (minute, instance, cpu, cpu_peak, memory, memory_peak, disk, tps, tps_low)
			WHERE r.instance IS NULL OR EXISTS (SELECT FROM instances i WHERE i.id = r.instance AND i.host_id = $1)
			ON CONFLICT (host_id, instance_id, minute) DO UPDATE SET cpu_avg = excluded.cpu_avg, cpu_peak = excluded.cpu_peak,
				memory_avg_mb = excluded.memory_avg_mb, memory_peak_mb = excluded.memory_peak_mb, disk_used_mb = excluded.disk_used_mb,
				tps_avg = excluded.tps_avg, tps_low = excluded.tps_low
			RETURNING coalesce(instance_id::text, '')`, hostID, minutes, ids, cpu, cpuPeak, memory, memoryPeak, disk, tps, tpsLow)
		if err != nil {
			return err
		}
		changed, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return err
	}
	// Both show their latest use. The hub joins repeated changes.
	seen := map[string]bool{}
	for _, id := range changed {
		if seen[id] {
			continue
		}
		seen[id] = true
		if id == "" {
			s.Hub.Changed("host", hostID)
		} else {
			s.Hub.Changed("instance", id)
		}
	}
	return nil
}

type limits struct {
	CPU    *float64 `json:"cpu_cores"`
	Memory *int64   `json:"memory_mb"`
	Disk   *int64   `json:"disk_mb"`
}

func (s *Service) getHostMetrics(q *httpapi.Request) (any, error) {
	var l limits
	err := s.Pool.QueryRow(q.Context(), `SELECT cpu_count::float8, memory_total_mb, disk_total_mb FROM hosts WHERE id = $1 AND removed_at IS NULL`, q.ID()).
		Scan(&l.CPU, &l.Memory, &l.Disk)
	if db.NotFound(err) {
		return nil, httpapi.NotFound("host")
	}
	if err != nil {
		return nil, err
	}
	return s.series(q, l, q.ID(), nil)
}

func (s *Service) getInstanceMetrics(q *httpapi.Request) (any, error) {
	var l limits
	var hostID string
	id := q.ID()
	err := s.Pool.QueryRow(q.Context(), `SELECT i.host_id::text, r.cpu_limit::float8, r.memory_mb FROM instances i
		LEFT JOIN LATERAL (SELECT cpu_limit, memory_mb FROM settings_revisions WHERE instance_id = i.id ORDER BY state = 'active' DESC, number DESC LIMIT 1) r ON true
		WHERE i.id = $1`, id).Scan(&hostID, &l.CPU, &l.Memory)
	if db.NotFound(err) {
		return nil, httpapi.NotFound("server")
	}
	if err != nil {
		return nil, err
	}
	return s.series(q, l, hostID, &id)
}

type point struct {
	Time       time.Time `json:"time"`
	CPU        float64   `json:"cpu_avg"`
	CPUPeak    float64   `json:"cpu_peak"`
	Memory     int64     `json:"memory_avg_mb"`
	MemoryPeak int64     `json:"memory_peak_mb"`
	Disk       *int64    `json:"disk_used_mb"`
	TPS        *float64  `json:"tps_avg"`
	TPSLow     *float64  `json:"tps_low"`
}

// steps are the lengths of time that a chart shows well, in minutes.
var steps = []int{1, 2, 5, 10, 15, 30, 60, 120, 180, 360, 720, 1440}

// stepFor returns the shortest step with at most most points between two times.
func stepFor(span time.Duration, most int) time.Duration {
	need := int(math.Ceil(span.Minutes() / float64(most-1))) // one more, because the first step is cut
	for _, m := range steps {
		if m >= need {
			return time.Duration(m) * time.Minute
		}
	}
	return time.Duration((need+1439)/1440) * 24 * time.Hour
}

func (s *Service) series(q *httpapi.Request, l limits, hostID string, instanceID *string) (any, error) {
	now := time.Now()
	from, to := now.Add(-24*time.Hour), now
	if t, err := q.Time("to"); err != nil {
		return nil, err
	} else if t != nil && t.Before(now) {
		to, from = *t, t.Add(-24*time.Hour)
	}
	if t, err := q.Time("from"); err != nil {
		return nil, err
	} else if t != nil {
		from = *t
	}
	r, err := s.retention(q.Context())
	if err != nil {
		return nil, err
	}
	if oldest := now.AddDate(0, 0, -r.MetricDays-1); from.Before(oldest) {
		from = oldest
	}
	most := 500
	if n, err := strconv.Atoi(q.URL.Query().Get("max_points")); err == nil {
		most = n
	}
	step := stepFor(max(0, to.Sub(from)), most)
	rows, err := s.Pool.Query(q.Context(), `SELECT date_bin($5::interval, minute, 'epoch'), avg(cpu_avg)::float8, max(cpu_peak)::float8,
			round(avg(memory_avg_mb))::bigint, max(memory_peak_mb)::bigint, (array_agg(disk_used_mb ORDER BY minute DESC) FILTER (WHERE disk_used_mb IS NOT NULL))[1],
			round(avg(tps_avg)::numeric, 1)::float8, round(min(tps_low)::numeric, 1)::float8
		FROM metric_samples WHERE host_id = ANY(ARRAY(SELECT id FROM hosts WHERE id = $1 OR $2::uuid IS NOT NULL)) -- a server can have moved
			AND instance_id IS NOT DISTINCT FROM $2::uuid AND minute >= date_bin($5::interval, $3, 'epoch') AND minute <= $4
		GROUP BY 1 ORDER BY 1`, hostID, instanceID, from, to, step)
	if err != nil {
		return nil, err
	}
	points, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p point, err error) {
		err = row.Scan(&p.Time, &p.CPU, &p.CPUPeak, &p.Memory, &p.MemoryPeak, &p.Disk, &p.TPS, &p.TPSLow)
		p.Time = p.Time.UTC()
		p.CPU, p.CPUPeak = math.Round(p.CPU*1000)/1000, math.Round(p.CPUPeak*1000)/1000
		return p, err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"step_seconds": int(step.Seconds()), "limits": l, "points": append([]point{}, points...)}, nil
}
