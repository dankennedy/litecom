# 0004: SQLite is the default store

- **Status:** Accepted
- **Date:** 2026-12-09 (owner)

## Context

Storage must be pluggable (owner's brief), and a deployment should be one container plus a volume
with no other services, for teams under 100 people.

## Decision

SQLite is the default storage, embedded in the server and kept on the `/data` volume. Storage stays
behind the `Store` interface, so other implementations (PostgreSQL first) can be added later and
must pass the same conformance suite.

## Consequences

- WAL mode with a single writer goroutine; FTS5 for search when it arrives in v1.
- Backups are SQLite online backups to the data volume.
- Driver: pure-Go `modernc.org/sqlite`, which keeps the binary static and cgo-free for easy
  arm64 builds. Benchmarked on 2026-12-09 against cgo `mattn/go-sqlite3` with the append
  transaction shape (WAL, `synchronous=FULL`, Linux container): 5.8 ms against 5.5 ms per durable
  append. The fsync dominates, so the 6% difference does not justify cgo.
