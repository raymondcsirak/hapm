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
}

// Recorder turns HAProxy's counters into rates.
type Recorder struct {
	Read func(context.Context) (map[string]apply.Counters, error)

	mu     sync.Mutex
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
		now, err := r.Read(ctx)
		if err != nil && !failing && ctx.Err() == nil {
			log.Printf("cannot read traffic: %v", err)
		}
		failing = err != nil
		r.record(now) // a failure is a gap of zeros
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (r *Recorder) record(now map[string]apply.Counters) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.series == nil {
		// Traffic from before the first reading has no known duration.
		r.series, r.last = map[string]*Series{}, now
		return
	}
	for key := range now {
		if r.series[key] == nil {
			r.series[key] = &Series{make([]float64, r.length), make([]float64, r.length), make([]float64, r.length)}
		}
	}
	r.length = min(r.length+1, points)
	for key, s := range r.series {
		c, before := now[key], r.last[key]
		s.Requests = push(s.Requests, c.Requests, before.Requests)
		s.Errors = push(s.Errors, c.Errors, before.Errors)
		s.Bytes = push(s.Bytes, c.Bytes, before.Bytes)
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
	delta := now - before
	if delta < 0 { // a reload starts the counters at zero
		delta = now
	}
	if len(values) == points {
		values = append(values[:0:0], values[1:]...)
	}
	return append(values, float64(delta)/Interval.Seconds())
}

// Get returns a copy of a series. Without traffic, it is all zeros.
func (r *Recorder) Get(key string) Series {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.series[key]
	if s == nil {
		return Series{make([]float64, r.length), make([]float64, r.length), make([]float64, r.length)}
	}
	return Series{append([]float64{}, s.Requests...), append([]float64{}, s.Errors...), append([]float64{}, s.Bytes...)}
}
