package main

import (
	"context"
	"database/sql"
	"errors"
	"sync"
)

// extraction is one run over the queue of requests.
type extraction struct {
	s        *Store
	c        *Client
	id       int64
	routes   []ExtractRoute
	byPath   map[string]ExtractRoute
	parked   map[string]bool
	pilot    bool
	progress func(string)
}

func extract(ctx context.Context, s *Store, c *Client, id int64, routes []ExtractRoute, progress func(string)) error {
	pilot, err := s.pilotSelection(id)
	if err != nil {
		return err
	}
	x := extraction{s: s, c: c, id: id, pilot: len(pilot) > 0, progress: progress, byPath: map[string]ExtractRoute{}}
	var seeds []ExtractTask
	if x.pilot {
		x.routes, seeds = restrictPilot(id, pilot, routes)
	} else {
		x.routes, seeds = routes, seedTasks(id, routes)
	}
	kinds, err := s.chosen(id)
	if err != nil {
		return err
	}
	x.parked = parkedRoutes(x.routes, kinds)
	park(seeds, x.parked)
	if err := s.EnqueueTasks(seeds); err != nil {
		return err
	}
	for _, r := range x.routes {
		x.byPath[r.Path] = r
	}
	if !x.pilot {
		// Whole lists first; then see, by sample, what they already hold.
		if err := x.catchUpListed(ctx); err != nil {
			return err
		}
		if err := x.drain(ctx, rankLists); err != nil {
			return err
		}
		progress("Checking what the lists already have")
		if err := x.sample(); err != nil {
			return err
		}
		if err := x.drain(ctx, rankSample); err != nil {
			return err
		}
		if err := x.settle(); err != nil {
			return err
		}
	}
	return x.drain(ctx, rankFiles)
}

// drain works off the queue up to a rank, also what that work adds to it,
// with several workers when the client is paced for them.
func (x *extraction) drain(ctx context.Context, upTo int) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu    sync.Mutex
		idle  = sync.NewCond(&mu)
		busy  int
		first error // why the run stops
		done  bool
		wg    sync.WaitGroup
	)
	stop := func(err error) { // with mu held
		if first == nil {
			first = err
		}
		done = true
		cancel()
		idle.Broadcast()
	}
	work := func() {
		defer wg.Done()
		mu.Lock()
		defer mu.Unlock()
		for !done {
			if err := ctx.Err(); err != nil {
				stop(err)
				return
			}
			t, err := x.s.claim(x.id, upTo)
			if errors.Is(err, sql.ErrNoRows) {
				if busy == 0 {
					done = true
					idle.Broadcast()
					return
				}
				idle.Wait() // another worker's page may add to the queue
				continue
			}
			if err != nil {
				stop(err)
				return
			}
			busy++
			mu.Unlock()
			err = x.run(ctx, t)
			mu.Lock()
			busy--
			if err != nil {
				stop(err)
				return
			}
			idle.Broadcast()
		}
	}
	workers := 1
	if x.c.Pacer != nil {
		workers = extractWorkers
	}
	for range workers {
		wg.Add(1)
		go work()
	}
	wg.Wait()
	return first
}

// run makes one request. An error it returns stops the run; one that only
// concerns this request is kept with it.
func (x *extraction) run(ctx context.Context, t ExtractTask) error {
	r, ok := x.byPath[t.Route]
	if !ok {
		return errors.New("saved route is not in the bundled allowlist")
	}
	x.progress(r.Family)
	err := extractTask(ctx, x.s, x.c, t, r, x.routes, x.parked, x.pilot)
	if err == nil {
		return nil
	}
	status, code := "failed", t.HTTP
	var cooldown *CooldownError
	var httpErr *extractHTTPError
	if errors.As(err, &httpErr) {
		code = httpErr.Code
	}
	switch {
	case ctx.Err() != nil:
		status, code = statusPending, 0 // paused in the middle: nobody's fault
	case errors.As(err, &cooldown):
		status = "waiting"
	case code == 403:
		status = "denied"
	case code == 404 || code == 410 || code == 204:
		status = "unavailable"
	}
	message := err.Error()
	if status == statusPending {
		message = ""
	}
	if e := x.s.TaskResult(t, status, code, message); e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if status == "waiting" || code == 401 {
		return err
	}
	return nil
}
