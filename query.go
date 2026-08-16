package asof

import (
	"fmt"
	"sort"
	"time"
)

// Range returns the observations for a series whose ObservedAt falls in
// [from, to], as known at the given time.
//
// Two different time axes are in play and mixing them up is the whole hazard of
// this package: from/to filter *when the facts were true*, knownAt filters
// *what had arrived*. Asking for last week's values as known today is a
// different question from asking as known last week, and both are legitimate.
func (s *Store) Range(series string, from, to, knownAt time.Time) ([]Observation, error) {
	if to.Before(from) {
		return nil, fmt.Errorf("%w: range end %s before start %s", ErrMalformed,
			to.UTC().Format(time.RFC3339), from.UTC().Format(time.RFC3339))
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	list := s.series[series]
	cut := sort.Search(len(list), func(i int) bool { return list[i].KnownAt.After(knownAt) })

	// Within the visible prefix, keep the latest arrival for each moment: a
	// range query should show the best information available at knownAt, not
	// every superseded revision.
	latest := make(map[int64]Observation)
	for _, o := range list[:cut] {
		if o.ObservedAt.Before(from) || o.ObservedAt.After(to) {
			continue
		}
		key := o.ObservedAt.UTC().UnixNano()
		if prev, ok := latest[key]; !ok || o.KnownAt.After(prev.KnownAt) {
			latest[key] = o
		}
	}
	out := make([]Observation, 0, len(latest))
	for _, o := range latest {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ObservedAt.Before(out[j].ObservedAt) })
	return out, nil
}

// LagStats summarizes how long facts take to reach this system.
type LagStats struct {
	N      int
	Min    time.Duration
	Median time.Duration
	P95    time.Duration
	Max    time.Duration
}

func (l LagStats) String() string {
	return fmt.Sprintf("n=%d min=%s median=%s p95=%s max=%s",
		l.N, l.Min, l.Median, l.P95, l.Max)
}

// Lag reports the distribution of KnownAt-ObservedAt for a series, or for every
// series when the name is empty.
//
// This is the number that tells you how far back a replay has to sit to be
// honest. If p95 lag is six hours, then scoring "as of now" is really scoring
// on data that is missing its most recent six hours, and a backtest that
// ignores that will look better than the live system ever can.
func (s *Store) Lag(series string) LagStats {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var lags []time.Duration
	collect := func(list []Observation) {
		for _, o := range list {
			lags = append(lags, o.KnownAt.Sub(o.ObservedAt))
		}
	}
	if series == "" {
		for _, list := range s.series {
			collect(list)
		}
	} else {
		collect(s.series[series])
	}
	if len(lags) == 0 {
		return LagStats{}
	}
	sort.Slice(lags, func(i, j int) bool { return lags[i] < lags[j] })

	return LagStats{
		N:      len(lags),
		Min:    lags[0],
		Median: lags[len(lags)/2],
		P95:    lags[percentileIndex(len(lags), 0.95)],
		Max:    lags[len(lags)-1],
	}
}

func percentileIndex(n int, p float64) int {
	i := int(float64(n) * p)
	if i >= n {
		i = n - 1
	}
	if i < 0 {
		i = 0
	}
	return i
}

// Compact drops observations that no as-of query on or after keepFrom could
// return, and reports how many went.
//
// The safety rule is what makes this usable at all: for every series it keeps
// the last observation known *before* keepFrom, because a query at keepFrom
// still needs it. Dropping everything older would silently turn a valid
// historical query into ErrNotFound — the failure would show up as a gap in a
// replay months later, long after the compaction that caused it.
//
// Anything still needed to answer queries after keepFrom is kept regardless.
func (s *Store) Compact(keepFrom time.Time) (dropped int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, ErrClosed
	}

	for name, list := range s.series {
		// Index of the first observation known at or after the cutoff.
		i := sort.Search(len(list), func(i int) bool { return !list[i].KnownAt.Before(keepFrom) })
		if i == 0 {
			continue // nothing older than the cutoff
		}
		// Keep list[i-1]: a query exactly at keepFrom resolves to it.
		keep := append([]Observation(nil), list[i-1:]...)
		dropped += len(list) - len(keep)
		s.series[name] = keep
	}
	s.count -= dropped
	return dropped, nil
}

// Watermark returns the latest KnownAt across the store: how current the data
// is, as opposed to how current it claims to be.
func (s *Store) Watermark() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var latest time.Time
	for _, list := range s.series {
		if len(list) == 0 {
			continue
		}
		if k := list[len(list)-1].KnownAt; k.After(latest) {
			latest = k
		}
	}
	return latest
}

// Stale returns the series whose most recent observation is older than maxAge
// relative to now, sorted by name.
//
// A silently stale feed is worse than a broken one: the numbers keep flowing
// and nothing errors, so the staleness only surfaces when someone acts on data
// from last Tuesday.
func (s *Store) Stale(now time.Time, maxAge time.Duration) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []string
	for name, list := range s.series {
		if len(list) == 0 {
			continue
		}
		if now.Sub(list[len(list)-1].KnownAt) > maxAge {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
