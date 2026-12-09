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
- Driver choice (pure-Go `modernc.org/sqlite`, keeping a static, cgo-free binary and easy arm64
  builds, or cgo `mattn/go-sqlite3`) is settled by a phase 0 benchmark; the pure-Go driver is the
  starting point.
