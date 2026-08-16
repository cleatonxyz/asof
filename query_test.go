package asof

import (
	"errors"
	"testing"
	"time"
)

func TestRangeSeparatesTheTwoTimeAxes(t *testing.T) {
	// The distinction the package exists for: ObservedAt filters when facts
	// were true, KnownAt filters what had arrived.
	s := New()
	if err := s.AppendAll([]Observation{
		obs("x", ts(1, 0), ts(1, 0), 10),
		obs("x", ts(2, 0), ts(2, 0), 20),
		obs("x", ts(3, 0), ts(3, 0), 30),
		// A revision of day 2, learned on day 9.
		obs("x", ts(2, 0), ts(9, 0), 22),
	}); err != nil {
		t.Fatal(err)
	}

	// As known on day 4: day 2 still reads 20.
	got, err := s.Range("x", ts(1, 0), ts(3, 0), ts(4, 0))
	if err != nil {
		t.Fatalf("Range: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d observations, want 3", len(got))
	}
	if got[1].Value != 20 {
		t.Fatalf("as known on day 4, day 2 should read 20, got %v", got[1].Value)
	}

	// As known on day 10: the revision is visible, and only once.
	got, err = s.Range("x", ts(1, 0), ts(3, 0), ts(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("a revision must replace, not duplicate: got %d", len(got))
	}
	if got[1].Value != 22 {
		t.Fatalf("as known on day 10, day 2 should read 22, got %v", got[1].Value)
	}
}

func TestRangeBoundsAreInclusive(t *testing.T) {
	s := New()
	for d := 1; d <= 5; d++ {
		if err := s.Append(obs("x", ts(d, 0), ts(d, 0), float64(d))); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Range("x", ts(2, 0), ts(4, 0), ts(9, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Value != 2 || got[2].Value != 4 {
		t.Fatalf("inclusive bounds expected, got %d values starting %v", len(got), got[0].Value)
	}
}

func TestRangeRejectsInvertedWindow(t *testing.T) {
	s := New()
	if _, err := s.Range("x", ts(5, 0), ts(1, 0), ts(9, 0)); !errors.Is(err, ErrMalformed) {
		t.Fatalf("got %v, want ErrMalformed", err)
	}
}

func TestLagMeasuresArrivalDelay(t *testing.T) {
	s := New()
	// Lags of 1h, 2h, 3h, 24h.
	for i, h := range []int{1, 2, 3, 24} {
		o := obs("x", ts(1, 0), ts(1, 0).Add(time.Duration(h)*time.Hour), float64(i))
		o.ObservedAt = ts(1, 0).Add(time.Duration(i) * time.Minute)
		o.KnownAt = o.ObservedAt.Add(time.Duration(h) * time.Hour)
		if err := s.Append(o); err != nil {
			t.Fatal(err)
		}
	}
	l := s.Lag("x")
	if l.N != 4 {
		t.Fatalf("N = %d, want 4", l.N)
	}
	if l.Min != time.Hour {
		t.Fatalf("Min = %s, want 1h", l.Min)
	}
	if l.Max != 24*time.Hour {
		t.Fatalf("Max = %s, want 24h", l.Max)
	}
	if l.Median < time.Hour || l.Median > 4*time.Hour {
		t.Fatalf("Median = %s, expected a few hours", l.Median)
	}
	// Empty name covers every series.
	if all := s.Lag(""); all.N != 4 {
		t.Fatalf("Lag(\"\") N = %d, want 4", all.N)
	}
	if none := s.Lag("missing"); none.N != 0 {
		t.Fatalf("unknown series should report nothing, got %+v", none)
	}
}

func TestCompactKeepsWhatQueriesStillNeed(t *testing.T) {
	// The safety rule: the last value known before the cutoff must survive, or
	// a query at the cutoff silently becomes ErrNotFound.
	s := New()
	if err := s.AppendAll([]Observation{
		obs("x", ts(1, 0), ts(1, 0), 1),
		obs("x", ts(2, 0), ts(2, 0), 2),
		obs("x", ts(3, 0), ts(3, 0), 3), // last before the cutoff
		obs("x", ts(6, 0), ts(6, 0), 6),
		obs("x", ts(7, 0), ts(7, 0), 7),
	}); err != nil {
		t.Fatal(err)
	}
	before := s.Snapshot(ts(9, 0)).Root

	dropped, err := s.Compact(ts(5, 0))
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if dropped != 2 {
		t.Fatalf("dropped %d, want 2", dropped)
	}
	if s.Len() != 3 {
		t.Fatalf("Len = %d, want 3", s.Len())
	}

	// A query at the cutoff still resolves, to the value that was in force.
	got, err := s.At("x", ts(5, 0))
	if err != nil {
		t.Fatalf("query at the cutoff broke: %v", err)
	}
	if got.Value != 3 {
		t.Fatalf("got %v, want 3", got.Value)
	}
	// Queries after the cutoff are untouched.
	if after := s.Snapshot(ts(9, 0)).Root; after != before {
		t.Fatal("compaction changed a snapshot it should not have")
	}
}

func TestCompactIsANoOpWhenNothingIsOldEnough(t *testing.T) {
	s := New()
	if err := s.Append(obs("x", ts(5, 0), ts(5, 0), 1)); err != nil {
		t.Fatal(err)
	}
	dropped, err := s.Compact(ts(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 0 || s.Len() != 1 {
		t.Fatalf("dropped=%d len=%d, want 0 and 1", dropped, s.Len())
	}
}

func TestCompactOnClosedStore(t *testing.T) {
	s := New()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Compact(ts(1, 0)); !errors.Is(err, ErrClosed) {
		t.Fatalf("got %v, want ErrClosed", err)
	}
}

func TestWatermarkAndStale(t *testing.T) {
	s := New()
	if err := s.AppendAll([]Observation{
		obs("fresh", ts(9, 0), ts(9, 0), 1),
		obs("stale", ts(1, 0), ts(1, 0), 1),
	}); err != nil {
		t.Fatal(err)
	}
	if got := s.Watermark(); !got.Equal(ts(9, 0)) {
		t.Fatalf("Watermark = %s, want %s", got, ts(9, 0))
	}
	stale := s.Stale(ts(9, 12), 24*time.Hour)
	if len(stale) != 1 || stale[0] != "stale" {
		t.Fatalf("Stale = %v, want [stale]", stale)
	}
	if none := s.Stale(ts(9, 12), 30*24*time.Hour); len(none) != 0 {
		t.Fatalf("nothing should be stale at a 30d threshold, got %v", none)
	}
	if empty := New().Watermark(); !empty.IsZero() {
		t.Fatal("an empty store has no watermark")
	}
}

func TestInclusionProof(t *testing.T) {
	s := New()
	if err := s.AppendAll([]Observation{
		obs("a", ts(1, 0), ts(1, 0), 1),
		obs("b", ts(1, 0), ts(1, 0), 2),
		obs("c", ts(1, 0), ts(1, 0), 3),
		obs("d", ts(1, 0), ts(1, 0), 4),
		obs("e", ts(1, 0), ts(1, 0), 5),
	}); err != nil {
		t.Fatal(err)
	}
	snap := s.Snapshot(ts(2, 0))

	for _, name := range []string{"a", "b", "c", "d", "e"} {
		p, err := snap.Prove(name)
		if err != nil {
			t.Fatalf("Prove(%s): %v", name, err)
		}
		if p.Root != snap.Root {
			t.Fatalf("proof names root %s, snapshot has %s", p.Root, snap.Root)
		}
		if !VerifyProof(p, snap.Values[name]) {
			t.Fatalf("proof for %s did not verify", name)
		}
	}
}

func TestProofRejectsSubstitutedObservation(t *testing.T) {
	// The proof must vouch for a specific observation, not merely for a series
	// name — otherwise any value could be presented under a proved key.
	s := New()
	if err := s.AppendAll([]Observation{
		obs("a", ts(1, 0), ts(1, 0), 1),
		obs("b", ts(1, 0), ts(1, 0), 2),
	}); err != nil {
		t.Fatal(err)
	}
	snap := s.Snapshot(ts(2, 0))
	p, err := snap.Prove("a")
	if err != nil {
		t.Fatal(err)
	}

	tampered := snap.Values["a"]
	tampered.Value = 999
	if VerifyProof(p, tampered) {
		t.Fatal("a substituted value must not verify against the proof")
	}
	// Nor should the proof verify against a different snapshot's root.
	if err := s.Append(obs("c", ts(3, 0), ts(3, 0), 3)); err != nil {
		t.Fatal(err)
	}
	p.Root = s.Snapshot(ts(4, 0)).Root
	if VerifyProof(p, snap.Values["a"]) {
		t.Fatal("proof verified against the wrong root")
	}
}

func TestProveUnknownSeries(t *testing.T) {
	s := New()
	if err := s.Append(obs("a", ts(1, 0), ts(1, 0), 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Snapshot(ts(2, 0)).Prove("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func TestProofSurvivesJSONRoundTrip(t *testing.T) {
	// A proof is only useful if it can be handed to somebody else.
	s := New()
	for _, n := range []string{"a", "b", "c"} {
		if err := s.Append(obs(n, ts(1, 0), ts(1, 0), 1)); err != nil {
			t.Fatal(err)
		}
	}
	snap := s.Snapshot(ts(2, 0))
	p, err := snap.Prove("b")
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsonRoundTrip(p)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyProof(b, snap.Values["b"]) {
		t.Fatal("proof did not survive a JSON round trip")
	}
}
