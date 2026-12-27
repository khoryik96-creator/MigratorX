package main

import (
	"context"
	"sync"
	"time"
)

const (
	extractWorkers = 6
	// How long a run waits by itself when JobAdder says to, or is down,
	// before it stops and asks for Resume.
	maxPause  = 15 * time.Minute
	maxOutage = 30 * time.Minute
)

// pacer spreads the requests of several workers evenly, as JobAdder asks,
// and finds the speed it allows: a little faster while all goes well, half
// the speed after "too many requests", then never quite that fast again
// until a long good stretch.
type pacer struct {
	mu       sync.Mutex
	interval time.Duration // between two requests
	floor    time.Duration // the shortest interval tried now
	fastest  time.Duration
	next     time.Time // when the next request may start
	paused   time.Time // JobAdder's own "not before"
	slowed   time.Time
	good     int // since the last change of speed
	streak   int // requests in a row that JobAdder could not serve
	outage   time.Time
}

func newPacer(start, fastest time.Duration, until time.Time) *pacer {
	return &pacer{interval: start, floor: fastest, fastest: fastest, paused: until}
}

const slowest = 2 * time.Second

// take waits for this request's turn.
func (p *pacer) take(ctx context.Context, wait func(context.Context, time.Duration) error) error {
	for {
		p.mu.Lock()
		now := time.Now()
		start := now
		if p.next.After(start) {
			start = p.next
		}
		if p.paused.After(start) {
			start = p.paused
		}
		if p.paused.Sub(now) > maxPause {
			until := p.paused
			p.mu.Unlock()
			return &CooldownError{Until: until}
		}
		p.next = start.Add(p.interval)
		p.mu.Unlock()
		if err := wait(ctx, start.Sub(now)); err != nil {
			return err
		}
		p.mu.Lock()
		again := p.paused.After(time.Now()) // told to wait meanwhile
		p.mu.Unlock()
		if !again {
			return nil
		}
	}
}

// throttled takes JobAdder's "too many requests, not before until".
func (p *pacer) throttled(until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if until.After(p.paused) {
		p.paused = until
	}
	p.good = 0
	if time.Since(p.slowed) < 5*time.Second {
		return // the other workers' requests of the same burst
	}
	p.slowed = time.Now()
	p.floor = min(slowest, p.interval*5/4)
	p.interval = min(slowest, max(p.interval*2, 50*time.Millisecond))
}

// served takes an answer, whatever it says.
func (p *pacer) served() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.streak = 0
	p.good++
	if p.good%100 == 0 {
		p.interval = max(p.floor, p.interval*17/20)
	}
	if p.good >= 1000 {
		p.good = 0
		p.floor = max(p.fastest, p.floor*9/10)
	}
}

// unserved takes a request that failed after its retries. A few in a row are
// those records' own trouble (again false); more is JobAdder or the internet
// being down: everyone waits a minute and tries again, up to maxOutage.
func (p *pacer) unserved() (again bool, stop error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.streak == 0 {
		p.outage = time.Now()
	}
	p.streak++
	if p.streak < 2*extractWorkers {
		return false, nil
	}
	until := time.Now().Add(time.Minute)
	if time.Since(p.outage) > maxOutage {
		return false, &CooldownError{Until: until}
	}
	if until.After(p.paused) {
		p.paused = until
	}
	return true, nil
}
