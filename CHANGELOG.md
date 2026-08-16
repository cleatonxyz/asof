# Changelog

Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Versioning is [SemVer](https://semver.org/); while on `v0` the public API may
change in a minor release.

## [Unreleased]

### Added

- `Snapshot.Prove` / `VerifyProof`: Merkle inclusion proofs, so one series can
  be checked against a published root without sharing the whole snapshot.
- `Store.Range`: window queries over ObservedAt at a chosen KnownAt, collapsing
  superseded revisions instead of returning them all.
- `Store.Lag` / `Watermark` / `Stale`: arrival-delay stats and staleness
  detection — the numbers that say whether a backtest is being flattered.
- `Store.Compact`: bounded retention that keeps the last observation before the
  cutoff, so historical queries do not silently become ErrNotFound.

### Changed

- Tree construction moved to `internal/merkle`, with its own tests covering
  every size from 1 to 33 and the domain separation that stops a node hash
  being replayed as a leaf.

## [0.1.0] - 2026-08-16

### Added

- Initial release.
