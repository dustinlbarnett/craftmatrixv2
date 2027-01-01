package ops

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strconv"
	"time"

	"craftmatrix/internal/agent/ops/engine"
)

const (
	speedEvery = 30 * time.Second
	// speedLead is how long before each sample of the observe package the game is
	// asked, so that the answer is there in time.
	speedLead = 5 * time.Second
	// speedLeast is the shortest time worth measuring.
	speedLeast = 20 * time.Second
	// speedRetry is the wait after a server gave no usable answer at all. Each
	// new connection writes two lines to its log.
	speedRetry = 10 * time.Minute
	fullSpeed  = 20.0
	// slow is where a server without players has to show that it is not paused.
	slow = 19.0
)

// gameTime is one answer of a server.
type gameTime struct {
	ticks   int64
	at      time.Time
	players int
}

// speed is how fast the game of one running container ticks. It is guarded by
// monitor.mu.
type speed struct {
	run       string // container and start
	following bool
	notBefore time.Time // of the next connection
	last      *gameTime
	tps       float64
	measured  time.Time // of tps
}

// followSpeed measures the speed of a running Java server in the background,
// unless that already happens. The connection stays open, because each new one
// costs a process and two lines in the server's log.
func (o *Ops) followSpeed(ctx context.Context, r Record, c engine.Container) {
	if r.Spec.proxy() || r.Spec.bedrock() {
		return
	}
	run := c.ID + " " + c.State.StartedAt
	o.seen.mu.Lock()
	defer o.seen.mu.Unlock()
	s := o.seen.speeds[r.ID]
	if s == nil || s.run != run {
		s = &speed{run: run}
		o.seen.speeds[r.ID] = s
	}
	if s.following || time.Now().Before(s.notBefore) {
		return
	}
	s.following = true
	go func() {
		answered, err := o.readSpeed(ctx, r, c.ID, s)
		o.seen.mu.Lock()
		defer o.seen.mu.Unlock()
		s.following = false
		if !answered {
			s.notBefore = time.Now().Add(speedRetry)
			if ctx.Err() == nil && o.seen.speeds[r.ID] == s {
				slog.Warn("the speed of a server could not be measured", "name", r.Spec.Name, "error", err)
			}
		}
	}()
}

// readSpeed asks for the game time until the connection ends. A server that
// hangs answers late, and the time until then counts.
func (o *Ops) readSpeed(ctx context.Context, r Record, container string, s *speed) (answered bool, err error) {
	command := "time query gametime"
	if r.Spec.Software == "paper" {
		command = "minecraft:" + command // plugins often have a command with this name
	}
	session, err := o.engine.Open(ctx, container, "", "rcon-cli")
	if err != nil {
		return false, err
	}
	defer session.Close()
	ask := func() (gameTime, error) {
		line, err := session.Ask(command)
		if err != nil {
			return gameTime{}, err
		}
		ticks, err := parseGameTime(line)
		o.seen.mu.Lock()
		defer o.seen.mu.Unlock()
		return gameTime{ticks, time.Now(), o.seen.live[r.ID].players.Online}, err
	}
	for {
		now, err := ask()
		if err != nil {
			return answered, err
		}
		answered = true
		o.seen.mu.Lock()
		last := s.last
		o.seen.mu.Unlock()
		paused := false
		if last != nil && now.players == 0 && last.tps(now) < slow {
			if err := wait(ctx, time.Second); err != nil {
				return answered, err
			}
			again, err := ask()
			if err != nil {
				return answered, err
			}
			paused = again.ticks == now.ticks
		}
		o.seen.mu.Lock()
		s.last = &now
		if last != nil {
			if tps, ok := last.speed(now, paused); ok {
				s.tps, s.measured = tps, now.at
			}
		}
		o.seen.mu.Unlock()
		if err := wait(ctx, untilNext(time.Now())); err != nil {
			return answered, err
		}
	}
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// untilNext is the time to the next question, a little before a sample.
func untilNext(now time.Time) time.Duration {
	next := now.Truncate(speedEvery).Add(speedEvery - speedLead)
	for next.Sub(now) < speedLeast {
		next = next.Add(speedEvery)
	}
	return next.Sub(now)
}

// tps is the speed between two answers. A server that catches up after a lag
// runs faster for a moment, which is not shown.
func (g gameTime) tps(now gameTime) float64 {
	return min(float64(now.ticks-g.ticks)/now.at.Sub(g.at).Seconds(), fullSpeed)
}

// speed is tps, if it says something about lag. Since Minecraft 1.21.2, the game
// stands still while nobody is online.
func (g gameTime) speed(now gameTime, paused bool) (float64, bool) {
	tps := g.tps(now)
	if now.ticks < g.ticks || !now.at.After(g.at) || paused || tps < slow && g.players == 0 && now.players > 0 {
		return 0, false
	}
	return math.Round(tps*10) / 10, true
}

var gameTimeRE = regexp.MustCompile(`time is (\d+)`)

// parseGameTime reads "The time is 797", or since Minecraft 26.1 "The game time
// is 1628 tick(s)".
func parseGameTime(line string) (int64, error) {
	m := gameTimeRE.FindStringSubmatch(colors.ReplaceAllString(line, ""))
	if m == nil {
		return 0, fmt.Errorf("unexpected answer %q to a question for the game time", line)
	}
	return strconv.ParseInt(m[1], 10, 64)
}

// TPS is how many ticks per second the game of an instance ran at, if that was
// measured since the last sample.
func (o *Ops) TPS(instanceID string) (float64, bool) {
	o.seen.mu.Lock()
	defer o.seen.mu.Unlock()
	s := o.seen.speeds[instanceID]
	if s == nil || time.Since(s.measured) > speedEvery {
		return 0, false
	}
	return s.tps, true
}
