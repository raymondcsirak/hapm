// Package traffic keeps the last hour of traffic in memory.
package traffic

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/raymondcsirak/hapm/internal/apply"
)

const (
	// Interval is the time between two points.
	Interval = 10 * time.Second
	points   = 360
)

// Series has one value for each interval, oldest first.
type Series struct {
	Requests []float64 `json:"requests"` // per second; connections for a TCP service
	Errors   []float64 `json:"errors"`   // answers with a 5xx status, per second
	Bytes    []float64 `json:"bytes"`    // in both directions, per second
	Response []float64 `json:"-"`        // average response time in ms; only for backends
}

// Recorder turns HAProxy's counters into rates.
type Recorder struct {
	// Read also returns an ID of the HAProxy worker that did the counting.
	Read func(context.Context) (worker string, counters map[string]apply.Counters, err error)

	mu     sync.Mutex
	worker string
	last   map[string]apply.Counters
	series map[string]*Series
	length int
}

// Run records until ctx ends.
func (r *Recorder) Run(ctx context.Context) {
	tick := time.NewTicker(Interval)
	defer tick.Stop()
	failing := false
	for {
		worker, now, err := r.Read(ctx)
		if err != nil && !failing && ctx.Err() == nil {
			log.Printf("cannot read traffic: %v", err)
		}
		failing = err != nil
		r.record(worker, now) // a failure is a gap of zeros
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (r *Recorder) record(worker string, now map[string]apply.Counters) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.series == nil {
		if now == nil {
			return
		}
		// Traffic from before the first reading has no known duration.
		r.series, r.worker, r.last = map[string]*Series{}, worker, now
		return
	}
	if now != nil && worker != r.worker { // a reload starts the counters at zero
		r.worker, r.last = worker, nil
	}
	for key := range now {
		if r.series[key] == nil {
			r.series[key] = r.zeros()
		}
	}
	r.length = min(r.length+1, points)
	for key, s := range r.series {
		c, before := now[key], r.last[key]
		s.Requests = push(s.Requests, c.Requests, before.Requests)
		s.Errors = push(s.Errors, c.Errors, before.Errors)
		s.Bytes = push(s.Bytes, c.Bytes, before.Bytes)
		response := float64(c.Response)
		if c.Requests == 0 && len(s.Response) > 0 { // HAProxy forgets it with a reload
			response = s.Response[len(s.Response)-1]
		}
		s.Response = add(s.Response, response)
		if _, ok := now[key]; !ok && idle(s.Requests) {
			delete(r.series, key) // deleted an hour ago
		}
	}
	if now != nil {
		r.last = now
	}
}

func idle(values []float64) bool {
	for _, v := range values {
		if v != 0 {
			return false
		}
	}
	return true
}

func push(values []float64, now, before int64) []float64 {
	delta := max(now-before, 0) // zero if there is no reading
	return add(values, float64(delta)/Interval.Seconds())
}

func add(values []float64, v float64) []float64 {
	if len(values) == points {
		values = append(values[:0:0], values[1:]...)
	}
	return append(values, v)
}

func (r *Recorder) zeros() *Series {
	return &Series{make([]float64, r.length), make([]float64, r.length), make([]float64, r.length), make([]float64, r.length)}
}

// Get returns a copy of a series. Without traffic, it is all zeros.
func (r *Recorder) Get(key string) Series {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.series[key]
	if s == nil {
		return *r.zeros()
	}
	return Series{append([]float64{}, s.Requests...), append([]float64{}, s.Errors...), append([]float64{}, s.Bytes...), append([]float64{}, s.Response...)}
}
