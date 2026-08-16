// Command replay shows look-ahead bias appearing and then being prevented.
//
//	go run ./examples/replay
package main

import (
	"fmt"
	"log"
	"time"

	"github.com/cleatonxyz/asof"
)

func main() {
	day := func(d int) time.Time { return time.Date(2026, 8, d, 0, 0, 0, 0, time.UTC) }

	s := asof.New()
	must(s.AppendAll([]asof.Observation{
		// What we believed on the 1st.
		{Series: "tvl:pool-a", ObservedAt: day(1), KnownAt: day(1), Value: 1_000_000, Source: "llama"},
		{Series: "tvl:pool-b", ObservedAt: day(1), KnownAt: day(1), Value: 400_000, Source: "llama"},
		// On the 5th the source restated the 1st: pool-a was never that big.
		{Series: "tvl:pool-a", ObservedAt: day(1), KnownAt: day(5), Value: 250_000, Source: "llama"},
	}))

	// A score computed on the 2nd, using only what had arrived by then.
	var scoredOn2nd float64
	must(s.Replay(day(2), func(snap asof.Snapshot) error {
		scoredOn2nd = snap.Values["tvl:pool-a"].Value
		fmt.Printf("as of Aug 2: pool-a = %.0f  root=%s\n", scoredOn2nd, short(snap.Root))
		return nil
	}))

	// The same query today sees the correction.
	var today float64
	must(s.Replay(day(9), func(snap asof.Snapshot) error {
		today = snap.Values["tvl:pool-a"].Value
		fmt.Printf("as of Aug 9: pool-a = %.0f  root=%s\n", today, short(snap.Root))
		return nil
	}))

	fmt.Printf("\nRecomputing the Aug 2 decision against today's data would use %.0f\n", today)
	fmt.Printf("instead of the %.0f it actually saw — a %.0f%% difference, invented\n",
		scoredOn2nd, 100*(scoredOn2nd-today)/scoredOn2nd)
	fmt.Println("entirely by asking the question later.")

	d := asof.Compare(s.Snapshot(day(2)), s.Snapshot(day(9)))
	fmt.Printf("\nCompare: changed=%v added=%v removed=%v\n", d.Changed, d.Added, d.Removed)

	rev := s.Revisions("tvl:pool-a")
	fmt.Printf("pool-a was restated %d time(s); the latest says %.0f for Aug 1.\n",
		len(rev), rev[0].Value)
}

func short(root string) string { return root[:12] }

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
