package asof

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func ts(day, hour int) time.Time {
	return time.Date(2026, 8, day, hour, 0, 0, 0, time.UTC)
}

func obs(series string, observed, known time.Time, v float64) Observation {
	return Observation{Series: series, ObservedAt: observed, KnownAt: known, Value: v, Source: "test"}
}

func TestAsOfIgnoresLaterKnowledge(t *testing.T) {
	// The whole point. A value learned on the 3rd must be invisible to a query
	// made as of the 2nd, even though it describes the 1st.
	s := New()
	if err := s.AppendAll([]Observation{
		obs("tvl", ts(1, 0), ts(1, 1), 100),
		obs("tvl", ts(1, 0), ts(3, 0), 42), // correction, arrived later
		obs("tvl", ts(2, 0), ts(2, 1), 90),
	}); err != nil {
		t.Fatalf("AppendAll: %v", err)
	}

	got, err := s.At("tvl", ts(2, 12))
	if err != nil {
		t.Fatalf("At: %v", err)
	}
	if got.Value != 90 {
		t.Fatalf("as of day 2 got %v, want 90 — a later correction leaked in", got.Value)
	}

	got, err = s.At("tvl", ts(4, 0))
	if err != nil {
		t.Fatalf("At: %v", err)
	}
	if got.Value != 42 {
		t.Fatalf("as of day 4 got %v, want the correction 42", got.Value)
	}
}

func TestAtBeforeAnythingKnown(t *testing.T) {
	s := New()
	if err := s.Append(obs("tvl", ts(5, 0), ts(5, 0), 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.At("tvl", ts(1, 0)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	if _, err := s.At("nope", ts(9, 0)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown series: got %v, want ErrNotFound", err)
	}
}

func TestOutOfOrderAppendsStaySorted(t *testing.T) {
	// Late arrivals are normal, so insertion cannot assume append order.
	s := New()
	for _, d := range []int{5, 1, 9, 3, 7} {
		if err := s.Append(obs("x", ts(d, 0), ts(d, 1), float64(d))); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []int{1, 3, 5, 7, 9} {
		got, err := s.At("x", ts(d, 12))
		if err != nil {
			t.Fatalf("At day %d: %v", d, err)
		}
		if got.Value != float64(d) {
			t.Fatalf("day %d: got %v", d, got.Value)
		}
	}
}

func TestKnownBeforeObservedRejected(t *testing.T) {
	// Learning something before it happened means the clocks are wrong.
	s := New()
	err := s.Append(obs("x", ts(5, 0), ts(4, 0), 1))
	if !errors.Is(err, ErrMalformed) {
		t.Fatalf("got %v, want ErrMalformed", err)
	}
}

func TestValidation(t *testing.T) {
	s := New()
	tests := []struct {
		name string
		o    Observation
	}{
		{"no series", Observation{ObservedAt: ts(1, 0), KnownAt: ts(1, 0)}},
		{"zero known_at", Observation{Series: "x", ObservedAt: ts(1, 0)}},
		{"zero observed_at", Observation{Series: "x", KnownAt: ts(1, 0)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Append(tc.o); !errors.Is(err, ErrMalformed) {
				t.Fatalf("got %v, want ErrMalformed", err)
			}
		})
	}
}

func TestRevisionsSurfaceCorrections(t *testing.T) {
	s := New()
	if err := s.AppendAll([]Observation{
		obs("a", ts(1, 0), ts(1, 1), 10),
		obs("a", ts(1, 0), ts(2, 0), 11), // revision of the same moment
		obs("a", ts(2, 0), ts(2, 1), 20), // new moment, not a revision
	}); err != nil {
		t.Fatal(err)
	}
	rev := s.Revisions("a")
	if len(rev) != 1 || rev[0].Value != 11 {
		t.Fatalf("got %+v, want the single revision to 11", rev)
	}
}

func TestSnapshotRootChangesWithData(t *testing.T) {
	s := New()
	if err := s.AppendAll([]Observation{
		obs("a", ts(1, 0), ts(1, 0), 1),
		obs("b", ts(1, 0), ts(1, 0), 2),
	}); err != nil {
		t.Fatal(err)
	}
	early := s.Snapshot(ts(1, 12))

	// Same cutoff, same data: the root must be stable.
	if again := s.Snapshot(ts(1, 12)); again.Root != early.Root {
		t.Fatalf("root not stable: %s vs %s", again.Root, early.Root)
	}

	if err := s.Append(obs("a", ts(2, 0), ts(2, 0), 99)); err != nil {
		t.Fatal(err)
	}
	later := s.Snapshot(ts(3, 0))
	if later.Root == early.Root {
		t.Fatal("root did not change after a value moved")
	}
	// And the earlier snapshot must not be retroactively altered.
	if s.Snapshot(ts(1, 12)).Root != early.Root {
		t.Fatal("a new append changed a past snapshot")
	}
}

func TestSnapshotRootIsOrderIndependent(t *testing.T) {
	// Two stores fed the same facts in different orders must agree, otherwise
	// roots cannot be compared across machines.
	a, b := New(), New()
	recs := []Observation{
		obs("x", ts(1, 0), ts(1, 0), 1),
		obs("y", ts(1, 0), ts(1, 0), 2),
		obs("z", ts(1, 0), ts(1, 0), 3),
	}
	if err := a.AppendAll(recs); err != nil {
		t.Fatal(err)
	}
	for i := len(recs) - 1; i >= 0; i-- {
		if err := b.Append(recs[i]); err != nil {
			t.Fatal(err)
		}
	}
	if a.Snapshot(ts(2, 0)).Root != b.Snapshot(ts(2, 0)).Root {
		t.Fatal("roots differ by insertion order")
	}
}

func TestEmptySnapshotHasStableRoot(t *testing.T) {
	s := New()
	r1 := s.Snapshot(ts(1, 0)).Root
	r2 := New().Snapshot(ts(5, 0)).Root
	if r1 != r2 || r1 == "" {
		t.Fatalf("empty roots must match and be non-empty: %q vs %q", r1, r2)
	}
}

func TestCompare(t *testing.T) {
	s := New()
	if err := s.AppendAll([]Observation{
		obs("keep", ts(1, 0), ts(1, 0), 1),
		obs("move", ts(1, 0), ts(1, 0), 10),
	}); err != nil {
		t.Fatal(err)
	}
	before := s.Snapshot(ts(1, 12))

	if err := s.AppendAll([]Observation{
		obs("move", ts(2, 0), ts(2, 0), 20),
		obs("new", ts(2, 0), ts(2, 0), 5),
	}); err != nil {
		t.Fatal(err)
	}
	after := s.Snapshot(ts(3, 0))

	d := Compare(before, after)
	if d.Empty() {
		t.Fatal("expected differences")
	}
	if len(d.Added) != 1 || d.Added[0] != "new" {
		t.Fatalf("Added = %v", d.Added)
	}
	if len(d.Removed) != 0 {
		t.Fatalf("Removed = %v", d.Removed)
	}
	if got, ok := d.Changed["move"]; !ok || got != [2]float64{10, 20} {
		t.Fatalf("Changed[move] = %v (present=%v)", got, ok)
	}
	if Compare(before, before).Empty() != true {
		t.Fatal("a snapshot compared with itself must be empty")
	}
}

func TestReplaySeesOnlyWhatWasKnown(t *testing.T) {
	s := New()
	if err := s.AppendAll([]Observation{
		obs("tvl", ts(1, 0), ts(1, 0), 100),
		obs("tvl", ts(1, 0), ts(9, 0), 5), // discovered much later
	}); err != nil {
		t.Fatal(err)
	}
	var seen float64
	if err := s.Replay(ts(2, 0), func(snap Snapshot) error {
		seen = snap.Values["tvl"].Value
		return nil
	}); err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if seen != 100 {
		t.Fatalf("replay saw %v, want the value that was actually known: 100", seen)
	}
}

func TestJSONLRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log.jsonl")

	sink, err := OpenJSONL(path)
	if err != nil {
		t.Fatalf("OpenJSONL: %v", err)
	}
	sink.Sync = true
	s := NewWithSink(sink)

	recs := []Observation{
		{Series: "a", ObservedAt: ts(1, 0), KnownAt: ts(1, 1), Value: 1.5, Source: "llama",
			Meta: map[string]string{"resp_hash": "abc"}},
		{Series: "b", ObservedAt: ts(1, 0), KnownAt: ts(1, 2), Value: 2, Source: "merkl"},
	}
	if err := s.AppendAll(recs); err != nil {
		t.Fatalf("AppendAll: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	back, err := LoadJSONLFile(path)
	if err != nil {
		t.Fatalf("LoadJSONLFile: %v", err)
	}
	if back.Len() != s.Len() {
		t.Fatalf("got %d records, want %d", back.Len(), s.Len())
	}
	// The root surviving a round trip is what makes the log trustworthy.
	if back.Snapshot(ts(2, 0)).Root != s.Snapshot(ts(2, 0)).Root {
		t.Fatal("root changed across persistence")
	}
	got, err := back.At("a", ts(2, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got.Meta["resp_hash"] != "abc" {
		t.Fatalf("provenance lost: %+v", got.Meta)
	}
}

func TestLoadJSONLReportsTruncatedLine(t *testing.T) {
	// A crash mid-write leaves a partial line. Skipping it silently would mean
	// a replay runs on fewer inputs than the original did.
	good := `{"series":"a","observed_at":"2026-08-01T00:00:00Z","known_at":"2026-08-01T00:00:00Z","value":1}`
	r := strings.NewReader(good + "\n" + `{"series":"b","obs`)
	if _, err := LoadJSONL(r); err == nil {
		t.Fatal("truncated line must be reported")
	} else if !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("error should name the line: %v", err)
	}
}

func TestConcurrentAppendAndQuery(t *testing.T) {
	s := New()
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 1; i <= 50; i++ {
				_ = s.Append(obs("shared", ts(1, 0).Add(time.Duration(i)*time.Minute),
					ts(1, 0).Add(time.Duration(w*100+i)*time.Minute), float64(i)))
				_, _ = s.At("shared", ts(9, 0))
				_ = s.Snapshot(ts(9, 0))
			}
		}(w)
	}
	wg.Wait()
	if s.Len() != 400 {
		t.Fatalf("got %d records, want 400", s.Len())
	}
}

func TestFingerprintDistinguishesValues(t *testing.T) {
	a := obs("x", ts(1, 0), ts(1, 0), 1)
	b := obs("x", ts(1, 0), ts(1, 0), 1.0000000000000002)
	if a.Fingerprint() == b.Fingerprint() {
		t.Fatal("fingerprints must separate values that differ in the last bit")
	}
	if a.Fingerprint() != obs("x", ts(1, 0), ts(1, 0), 1).Fingerprint() {
		t.Fatal("fingerprint must be stable for identical input")
	}
}

func TestSinkErrorsPropagate(t *testing.T) {
	sink, err := OpenJSONL(filepath.Join(t.TempDir(), "x.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	s := NewWithSink(sink)
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	// Appending after the sink is closed must fail loudly rather than keep the
	// record in memory only, which would make the log disagree with the store.
	if err := s.Append(obs("a", ts(1, 0), ts(1, 0), 1)); err == nil {
		t.Fatal("append to a closed sink must error")
	}
	if s.Len() != 0 {
		t.Fatal("failed append must not be recorded in memory")
	}
	_ = os.Remove("unused")
}

// jsonRoundTrip marshals and unmarshals a proof, which is the only way one is
// ever actually used: built here, checked somewhere else.
func jsonRoundTrip(p Proof) (Proof, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return Proof{}, err
	}
	var out Proof
	if err := json.Unmarshal(b, &out); err != nil {
		return Proof{}, err
	}
	return out, nil
}
