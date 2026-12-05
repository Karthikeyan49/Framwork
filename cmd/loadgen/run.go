package main

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"
)

type runOptions struct {
	Rate        int           `json:"scenarios_per_second"`
	Concurrency int           `json:"concurrency"`
	Duration    time.Duration `json:"duration_ns"`
	Warmup      time.Duration `json:"warmup_ns"`
}

func (o runOptions) valid() bool {
	return o.Rate >= 1 && o.Rate <= 1000 && o.Concurrency >= 1 && o.Concurrency <= 256 &&
		o.Duration >= time.Second && o.Duration <= 10*time.Minute && o.Warmup >= 0 && o.Warmup <= time.Minute &&
		int64(o.Rate)*int64(o.Duration+o.Warmup)/int64(time.Second) <= 300000
}

// Use a shuffled bag with exact weights each cycle. Per-class visit counters
// independently walk the roster to avoid ties between traffic weights and N/M.
type schedule struct {
	bag  []string
	rng  *rand.Rand
	next map[string]int
}

func newSchedule(seed int64) *schedule {
	s := &schedule{rng: rand.New(rand.NewPCG(uint64(seed), 18)), next: make(map[string]int)}
	for _, c := range mix {
		for range c.weight {
			s.bag = append(s.bag, c.class)
		}
	}
	return s
}

func (s *schedule) job(slot, tenants, users int) job {
	i := slot % len(s.bag)
	if i == 0 {
		s.rng.Shuffle(len(s.bag), func(a, b int) { s.bag[a], s.bag[b] = s.bag[b], s.bag[a] })
	}
	class := s.bag[i]
	n := s.next[class]
	s.next[class]++
	j := job{class: class, tenant: n % tenants, user: n / tenants % users, ordinal: n}
	if class == "workflow_create" {
		j.tenant = 0 // One existing worker login, one authenticated tenant assignment.
	}
	return j
}

type phase struct {
	stats            map[string]*classStats
	offered, started int
	seconds          float64
	interrupted      bool
}

func runPhase(ctx context.Context, f fixture, o runOptions, duration time.Duration, execute func(context.Context, job, func(sample))) phase {
	p := phase{stats: make(map[string]*classStats)}
	for _, class := range routeClasses() {
		p.stats[class] = &classStats{Errors: make(map[string]int), ClientSkips: make(map[string]int)}
	}
	if duration == 0 {
		return p
	}
	results := make(chan sample, o.Concurrency*2)
	populateDone := make(chan struct{})
	go func() {
		defer close(populateDone)
		for s := range results {
			p.stats[s.class].add(s)
		}
	}()
	var wg sync.WaitGroup
	slots := make(chan struct{}, o.Concurrency)
	start := time.Now()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	s := newSchedule(f.Seed)
	count := int(duration * time.Duration(o.Rate) / time.Second)
	for i := range count {
		due := start.Add(time.Duration(i) * time.Second / time.Duration(o.Rate))
		if wait := time.Until(due); wait > 0 {
			timer.Reset(wait)
			select {
			case <-ctx.Done():
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			p.interrupted = true
			break
		}
		j := s.job(i, f.Tenants, f.Users)
		p.offered++
		next := start.Add(time.Duration(i+1) * time.Second / time.Duration(o.Rate))
		if !time.Now().Before(next) {
			results <- sample{class: j.class, failure: "generator_late"}
			continue
		}
		select {
		case slots <- struct{}{}:
			p.started++
			wg.Go(func() {
				defer func() { <-slots }()
				execute(ctx, j, func(s sample) { results <- s })
			})
		default:
			results <- sample{class: j.class, failure: "client_saturated"}
		}
	}
	// Include the entire offer window, even if the final job completed early.
	if wait := time.Until(start.Add(duration)); wait > 0 && ctx.Err() == nil {
		timer.Reset(wait)
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	wg.Wait()
	close(results)
	<-populateDone
	p.interrupted = p.interrupted || ctx.Err() != nil
	p.seconds = time.Since(start).Seconds()
	return p
}
