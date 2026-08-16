// Package asof stores observations so that a past decision can be reproduced
// from exactly the inputs it saw.
//
// The problem it solves is look-ahead bias. A metric published on Monday was
// computed from what was known on Monday. Recompute it a week later against a
// live database and the inputs have moved: values were revised, late data
// arrived, sources were backfilled. The new number looks better than the
// original decision deserved, and the published track record becomes fiction.
//
// asof keeps two timestamps for every value. ObservedAt is when the fact was
// true in the world; KnownAt is when this system learned it. Queries are made
// against KnownAt, so a replay sees only what had actually arrived by then —
// including the stale values that were later corrected.
package asof

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNotFound means no value was known for that series at that time.
	ErrNotFound = errors.New("asof: no observation known at that time")
	// ErrClosed means the store was closed.
	ErrClosed = errors.New("asof: store closed")
	// ErrMalformed means a record failed validation.
	ErrMalformed = errors.New("asof: malformed record")
)

// Observation is one recorded fact.
type Observation struct {
	// Series identifies what is being measured, e.g. "tvl:base:0xabc".
	Series string `json:"series"`
	// ObservedAt is when the fact was true in the world.
	ObservedAt time.Time `json:"observed_at"`
	// KnownAt is when this system learned it. Queries filter on this.
	KnownAt time.Time `json:"known_at"`
	// Value is the measurement.
	Value float64 `json:"value"`
	// Source records where it came from, so a disputed number can be traced.
	Source string `json:"source"`
	// Meta carries optional provenance, e.g. the response hash of the fetch.
	Meta map[string]string `json:"meta,omitempty"`
}

func (o Observation) validate() error {
	if o.Series == "" {
		return fmt.Errorf("%w: empty series", ErrMalformed)
	}
	if o.KnownAt.IsZero() {
		return fmt.Errorf("%w: series %q has zero known_at", ErrMalformed, o.Series)
	}
	if o.ObservedAt.IsZero() {
		return fmt.Errorf("%w: series %q has zero observed_at", ErrMalformed, o.Series)
	}
	if o.KnownAt.Before(o.ObservedAt) {
		// Learning something before it happened means the clocks are wrong, and
		// silently accepting it would produce replays that cannot occur.
		return fmt.Errorf("%w: series %q known_at %s precedes observed_at %s",
			ErrMalformed, o.Series, o.KnownAt.UTC().Format(time.RFC3339), o.ObservedAt.UTC().Format(time.RFC3339))
	}
	return nil
}

// Fingerprint is the content hash of an observation. Two stores holding the
// same facts produce the same fingerprints, which is what makes snapshot roots
// comparable across machines.
func (o Observation) Fingerprint() string {
	var b strings.Builder
	b.WriteString(o.Series)
	b.WriteByte('\x00')
	b.WriteString(o.ObservedAt.UTC().Format(time.RFC3339Nano))
	b.WriteByte('\x00')
	b.WriteString(o.KnownAt.UTC().Format(time.RFC3339Nano))
	b.WriteByte('\x00')
	// Value is formatted with full precision so the hash does not depend on how
	// it happens to print.
	fmt.Fprintf(&b, "%x", o.Value)
	b.WriteByte('\x00')
	b.WriteString(o.Source)
	for _, k := range sortedKeys(o.Meta) {
		b.WriteByte('\x00')
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(o.Meta[k])
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func sortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Store is an append-only observation log with as-of queries.
//
// It is safe for concurrent use. Appends never modify or delete an existing
// record: a correction is a new observation with a later KnownAt, so the
// original stays visible to any replay that ran before the correction arrived.
type Store struct {
	mu     sync.RWMutex
	series map[string][]Observation // each slice sorted by KnownAt
	count  int
	closed bool
	sink   Sink
}

// Sink persists appended observations. It is optional; a Store with no sink
// keeps everything in memory.
type Sink interface {
	Append(Observation) error
	Close() error
}

// New returns an empty in-memory store.
func New() *Store {
	return &Store{series: make(map[string][]Observation)}
}

// NewWithSink returns a store that also writes every append to sink.
func NewWithSink(sink Sink) *Store {
	s := New()
	s.sink = sink
	return s
}

// Append records an observation.
func (s *Store) Append(o Observation) error {
	if err := o.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if s.sink != nil {
		if err := s.sink.Append(o); err != nil {
			return fmt.Errorf("asof: sink append: %w", err)
		}
	}
	list := s.series[o.Series]
	// Keep each series sorted by KnownAt so queries are a binary search. Late
	// arrivals are normal, so this cannot assume append order.
	i := sort.Search(len(list), func(i int) bool { return list[i].KnownAt.After(o.KnownAt) })
	list = append(list, Observation{})
	copy(list[i+1:], list[i:])
	list[i] = o
	s.series[o.Series] = list
	s.count++
	return nil
}

// AppendAll records many observations, stopping at the first invalid one.
func (s *Store) AppendAll(obs []Observation) error {
	for i, o := range obs {
		if err := s.Append(o); err != nil {
			return fmt.Errorf("index %d: %w", i, err)
		}
	}
	return nil
}

// At returns the most recent observation for a series that was known at t.
//
// This is the query that prevents look-ahead bias: a value recorded later,
// even one describing an earlier moment, is invisible.
func (s *Store) At(series string, t time.Time) (Observation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	list := s.series[series]
	i := sort.Search(len(list), func(i int) bool { return list[i].KnownAt.After(t) })
	if i == 0 {
		return Observation{}, fmt.Errorf("%w: series %q at %s", ErrNotFound, series, t.UTC().Format(time.RFC3339))
	}
	return list[i-1], nil
}

// HistoryAt returns every observation for a series known at t, oldest first.
func (s *Store) HistoryAt(series string, t time.Time) []Observation {
	s.mu.RLock()
	defer s.mu.RUnlock()

	list := s.series[series]
	i := sort.Search(len(list), func(i int) bool { return list[i].KnownAt.After(t) })
	return append([]Observation(nil), list[:i]...)
}

// Revisions returns the observations for a series that describe the same
// ObservedAt moment but arrived later: the corrections.
//
// A series with many revisions is a series whose published numbers moved after
// the fact, which is worth knowing before trusting a backtest built on it.
func (s *Store) Revisions(series string) []Observation {
	s.mu.RLock()
	defer s.mu.RUnlock()

	seen := make(map[int64]int)
	var out []Observation
	for _, o := range s.series[series] {
		key := o.ObservedAt.UTC().UnixNano()
		seen[key]++
		if seen[key] > 1 {
			out = append(out, o)
		}
	}
	return out
}

// Series returns the known series names, sorted.
func (s *Store) Series() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]string, 0, len(s.series))
	for k := range s.series {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Len is the total number of observations held.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.count
}

// Close releases the sink, if any.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.sink != nil {
		return s.sink.Close()
	}
	return nil
}
