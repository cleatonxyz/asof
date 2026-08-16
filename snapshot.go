package asof

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"time"
)

// Snapshot is the set of values a series held as of one instant, plus a root
// that identifies the whole set.
//
// Publish the root next to a number and anyone can later check that a claimed
// reproduction used the same inputs — not similar inputs, the same ones.
type Snapshot struct {
	// KnownAt is the cutoff: only observations known by this time are included.
	KnownAt time.Time `json:"known_at"`
	// Values maps series to the observation in force at the cutoff.
	Values map[string]Observation `json:"values"`
	// Root is a Merkle root over the included observations.
	Root string `json:"root"`
}

// Snapshot builds the as-of view across every series.
func (s *Store) Snapshot(t time.Time) Snapshot {
	names := s.Series()
	values := make(map[string]Observation, len(names))
	for _, name := range names {
		o, err := s.At(name, t)
		if err != nil {
			continue // series had nothing known yet at t
		}
		values[name] = o
	}
	return Snapshot{KnownAt: t.UTC(), Values: values, Root: rootOf(values)}
}

// rootOf builds a Merkle root over the observations, ordered by series name.
//
// A plain hash of the concatenation would do for detecting change, but a tree
// lets a single series be proved a member of a published snapshot without
// handing over the entire snapshot.
func rootOf(values map[string]Observation) string {
	if len(values) == 0 {
		return hex.EncodeToString(sha256.New().Sum(nil))
	}
	names := make([]string, 0, len(values))
	for k := range values {
		names = append(names, k)
	}
	sort.Strings(names)

	level := make([][]byte, 0, len(names))
	for _, n := range names {
		// Leaves are domain-separated so a leaf hash can never be replayed as
		// an internal node hash.
		h := sha256.New()
		h.Write([]byte{0x00})
		h.Write([]byte(n))
		h.Write([]byte{0x00})
		h.Write([]byte(values[n].Fingerprint()))
		level = append(level, h.Sum(nil))
	}

	for len(level) > 1 {
		next := make([][]byte, 0, (len(level)+1)/2)
		for i := 0; i < len(level); i += 2 {
			h := sha256.New()
			h.Write([]byte{0x01})
			h.Write(level[i])
			if i+1 < len(level) {
				h.Write(level[i+1])
			} else {
				// Odd node duplicated. Domain separation on the leaf prefix
				// keeps this from being confusable with a real pair.
				h.Write(level[i])
			}
			next = append(next, h.Sum(nil))
		}
		level = next
	}
	return hex.EncodeToString(level[0])
}

// Diff reports how two snapshots differ. Comparing roots says whether anything
// changed; this says what.
type Diff struct {
	Added   []string              // series present only in b
	Removed []string              // series present only in a
	Changed map[string][2]float64 // series whose value moved: [old, new]
}

// Empty reports whether the two snapshots hold the same values.
func (d Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Changed) == 0
}

// Compare diffs two snapshots.
func Compare(a, b Snapshot) Diff {
	d := Diff{Changed: make(map[string][2]float64)}
	for name, av := range a.Values {
		bv, ok := b.Values[name]
		if !ok {
			d.Removed = append(d.Removed, name)
			continue
		}
		if av.Value != bv.Value {
			d.Changed[name] = [2]float64{av.Value, bv.Value}
		}
	}
	for name := range b.Values {
		if _, ok := a.Values[name]; !ok {
			d.Added = append(d.Added, name)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Removed)
	return d
}

// Replay runs fn against the snapshot as of t, so a computation can be rerun
// on exactly the inputs it had.
//
// It exists to make the correct thing the easy thing: the alternative is
// querying the live store inside the computation and quietly picking up data
// that arrived afterwards.
func (s *Store) Replay(t time.Time, fn func(Snapshot) error) error {
	return fn(s.Snapshot(t))
}
