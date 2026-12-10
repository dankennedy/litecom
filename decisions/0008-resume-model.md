# 0008: Resume by server-wide position, order by per-channel sequence

- **Status:** Accepted
- **Date:** 2026-12-10 (owner, Q-12)

## Decision

Each channel numbers its events 1, 2, 3... (`seq`) for ordering and gap detection. Every event
also has a server-wide `pos`. A reconnecting client sends the highest `pos` it holds and the server
replays every visible event after it, then switches to live delivery (plan 002 §5).

## Consequences

- One number to resume from, however many channels a user is in, and channels joined while offline
  arrive with the replay.
- `Welcome.memberships` is authoritative for which channels a client should keep.
