package traffic

import (
	"slices"
	"testing"

	"github.com/raymondcsirak/hapm/internal/apply"
)

func TestRates(t *testing.T) {
	var r Recorder
	counters := func(requests int64) map[string]apply.Counters {
		return map[string]apply.Counters{"a": {Requests: requests, Errors: requests / 10, Bytes: requests * 100, Response: requests}}
	}
	r.record("", nil)
	r.record("1", counters(1000)) // the start is unknown, so this is no rate
	r.record("1", counters(1100))
	r.record("2", counters(50)) // after a reload
	r.record("", nil)           // HAProxy did not answer
	r.record("2", counters(70))
	r.record("3", counters(90)) // after a reload, and already higher
	if got := r.Get("a").Requests; !slices.Equal(got, []float64{10, 5, 0, 2, 9}) {
		t.Errorf("requests: %v", got)
	}
	if got := r.Get("a").Bytes; !slices.Equal(got, []float64{1000, 500, 0, 200, 900}) {
		t.Errorf("bytes: %v", got)
	}
	if got := r.Get("a").Response; !slices.Equal(got, []float64{1100, 50, 50, 70, 90}) {
		t.Errorf("response time: %v", got)
	}
	if got := r.Get("new").Errors; !slices.Equal(got, []float64{0, 0, 0, 0, 0}) {
		t.Errorf("no traffic: %v", got)
	}
	for range points {
		r.record("3", map[string]apply.Counters{})
	}
	if len(r.series) != 0 || len(r.Get("a").Requests) != points {
		t.Errorf("%d series, %d points", len(r.series), len(r.Get("a").Requests))
	}
}
