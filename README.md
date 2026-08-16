# asof

Store observations so a past decision can be reproduced from exactly the inputs
it saw. Go, no dependencies.

> **Status: v0.** The API can still change.

## The bug this prevents

A number published on Monday was computed from what was known on Monday.
Recompute it a week later against a live database and the inputs have moved:
values were revised, late data arrived, a source backfilled. The rerun looks
better than the original decision deserved, and the track record you publish
becomes fiction — not through dishonesty, just through querying the present.

`asof` keeps two timestamps on every value:

| | meaning |
|---|---|
| `ObservedAt` | when the fact was true in the world |
| `KnownAt` | when this system learned it |

Queries filter on `KnownAt`. A replay therefore sees the stale values that were
in force at the time, including the ones later corrected.

## Install

```bash
go get github.com/cleatonxyz/asof
```

## Use

```go
s := asof.New()

s.Append(asof.Observation{
    Series:     "tvl:base:0xabc",
    ObservedAt: monday,
    KnownAt:    monday.Add(time.Hour), // it took an hour to reach us
    Value:      1_200_000,
    Source:     "defillama",
    Meta:       map[string]string{"resp_hash": h},
})

// What did we know on Tuesday?
o, err := s.At("tvl:base:0xabc", tuesday)

// Rerun a computation on exactly that view
err = s.Replay(tuesday, func(snap asof.Snapshot) error {
    score := compute(snap.Values)
    log.Println("inputs:", snap.Root) // publish this next to the score
    return nil
})
```

Runnable version: `go run ./examples/replay`.

## Snapshots and roots

`Snapshot(t)` returns every series as of `t`, plus a Merkle root over the
included observations. Publish the root next to a number and anyone can later
check a claimed reproduction used *the same* inputs, not similar ones.

Roots are order-independent: two stores fed the same facts in different orders
produce the same root, so they can be compared across machines.

`Compare(a, b)` says what moved between two snapshots — added, removed, and
changed series — when the roots tell you that something did.

## Persistence

```go
sink, _ := asof.OpenJSONL("observations.jsonl")
sink.Sync = true            // fsync each append
s := asof.NewWithSink(sink)
...
back, _ := asof.LoadJSONLFile("observations.jsonl")
```

JSON Lines, chosen for recovery over speed: a truncated write costs the last
line rather than the file, and the log stays greppable when something needs
auditing at 3am.

## Decisions worth knowing

**Append-only, always.** A correction is a new observation with a later
`KnownAt`, never an edit. `Revisions(series)` lists the moments that were
restated later — a series with many revisions is one whose published numbers
moved after the fact, which is worth knowing before trusting a backtest built
on it.

**`KnownAt` before `ObservedAt` is rejected.** Learning something before it
happened means the clocks are wrong, and accepting it would produce replays
that could never have occurred.

**A truncated last line is an error, not a skip.** That line is the signature of
a crash mid-write. Silently dropping it means the replay quietly runs on fewer
inputs than the original did.

## Roadmap

- Merkle inclusion proofs (prove one series was in a published root without
  handing over the snapshot)
- pluggable sinks (SQLite, object storage)
- compaction that preserves as-of semantics

## License

MIT
