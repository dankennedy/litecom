# 0015: Calls through an SFU in litecomd

- **Status:** Accepted
- **Date:** 2026-12-10 (owner, Q-70, Q-72, Q-75, Q-77; plan 006)

## Decision

- Every voice and video call, one-to-one included, goes through a selective forwarding unit built
  into `litecomd` on Pion. Clients connect only to the server; there is no peer-to-peer path and no
  external STUN, TURN or media server.
- A call belongs to a channel, one active call per channel. Calls in DMs and group DMs ring for 30
  seconds; calls in channels do not ring.
- Call history is in the channel's event log: `CallStarted` and `CallEnded` (ended, missed,
  declined, server restart) go through the sequencer. A missed call counts as a mention for those
  it rang.
- Any channel member may start a call.

## Consequences

- Calls work wherever the server is reachable, with no internet; the server carries every call's
  media, so its bandwidth bounds call size.
- Signalling uses the existing WebSocket; live call state is pushed, never stored.
- Media is decrypted at the server (consistent with decision 0009).
