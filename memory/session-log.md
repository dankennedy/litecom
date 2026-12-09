# Session log

Append-only, dated handoff log so continuity travels with the repository across machines.
**Newest entry first.** Each entry: what was done, decisions, what is next, environment notes.
Distil the session; never paste raw transcripts, credentials or real data.

> New machine: clone, then follow `memory/project-state.md` → "▶ Start here".

## 2026-12-09: Project created, initial design

- **Owner's brief:** a lightweight Slack-style chat for teams under 100, for use where standard
  comms are unavailable. Channels, DMs, markdown, slash-command extensions (`/giphy`), webhooks in
  and out, avatars, threads; separate frontend and backend so browser, desktop and TUI clients can
  share one protocol; efficiency and reliable delivery paramount; one Docker image with pluggable
  storage; voice (WebRTC) deferred.
- **Done:**
  - Surveyed Slack, Mattermost, Rocket.Chat, Zulip, Matrix/Element and Discord into a feature
    table with MVP, v1, later and no markings (plan 001).
  - Proposed the architecture: one Go process, in-memory hub, client idempotency keys,
    per-channel sequence numbers, persist before ack, gap fill and resume, transactional webhook
    outbox, SQLite default store behind a conformance-tested interface.
  - Created the public repository and the dataui-style continuity structure (AGENTS.md, plans,
    decisions, questions, designs, memory, `/catch-up`), MIT licence.
- **Owner decisions:** Go (0001), the proposed MVP core (0002), public `dankennedy/litecom` with
  MIT (0003), SQLite as the default store (0004), an efficient binary wire format (0005:
  protobuf, chosen over MessagePack because one schema keeps independent clients compatible).
- **Next:** owner reviews plan 001 and the phase 0 questions; then phase 0.
- **Environment:** Go install started via winget; not yet confirmed.
