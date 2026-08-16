package asof

import (
	"encoding/hex"
	"fmt"
	"sort"
	"time"

	"github.com/cleatonxyz/asof/internal/merkle"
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
// A plain hash of the concatenation would detect change just as well, but a
// tree lets one series be proved a member of a published snapshot without
// handing over the whole snapshot.
func rootOf(values map[string]Observation) string {
	return merkle.Root(leavesOf(values))
}

func leavesOf(values map[string]Observation) []merkle.Leaf {
	out := make([]merkle.Leaf, 0, len(values))
	for name, o := range values {
		out = append(out, merkle.Leaf{Key: name, Value: o.Fingerprint()})
	}
	return out
}

// Proof is an inclusion proof for one series in a snapshot.
type Proof struct {
	// Series is the proved series name.
	Series string `json:"series"`
	// Fingerprint is the observation's content hash.
	Fingerprint string `json:"fingerprint"`
	// Root is the snapshot root the proof is against.
	Root string `json:"root"`
	// Path is the sibling chain, opaque to callers.
	Path []ProofStep `json:"path"`
}

// ProofStep is one hop up the tree.
type ProofStep struct {
	Hash  string `json:"hash"`
	Right bool   `json:"right"`
}

// Prove builds an inclusion proof for one series.
//
// This is what makes a published root useful to somebody else: they can check
// that the value you claim was in the snapshot really was, without you handing
// over every other series in it.
func (s Snapshot) Prove(series string) (Proof, error) {
	o, ok := s.Values[series]
	if !ok {
		return Proof{}, fmt.Errorf("%w: series %q not in snapshot", ErrNotFound, series)
	}
	mp, err := merkle.Prove(leavesOf(s.Values), series)
	if err != nil {
		return Proof{}, fmt.Errorf("asof: %w", err)
	}
	p := Proof{Series: series, Fingerprint: o.Fingerprint(), Root: s.Root}
	for _, step := range mp.Path {
		p.Path = append(p.Path, ProofStep{Hash: hex.EncodeToString(step.Hash), Right: step.Right})
	}
	return p, nil
}

// VerifyProof checks a proof against the root it names.
//
// It takes the observation rather than trusting the fingerprint in the proof:
// a proof that vouches for its own claimed content proves nothing.
func VerifyProof(p Proof, o Observation) bool {
	if o.Fingerprint() != p.Fingerprint {
		return false
	}
	mp := merkle.Proof{Key: p.Series, Value: p.Fingerprint}
	for _, step := range p.Path {
		h, err := hex.DecodeString(step.Hash)
		if err != nil {
			return false
		}
		mp.Path = append(mp.Path, merkle.Step{Hash: h, Right: step.Right})
	}
	return merkle.Verify(mp, p.Root)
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
