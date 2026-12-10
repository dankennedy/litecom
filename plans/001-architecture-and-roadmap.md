# 001: Architecture and roadmap

- **Status:** Proposed (2026-12-09). Backend language and MVP scope accepted 2026-12-09
  (decisions 0001, 0002); SQLite default and protobuf wire format accepted 2026-12-09 (decisions 0004, 0005). Open points are in [questions/README.md](../questions/README.md).
- **Scope:** the whole system, at the level needed to sequence work. Topic plans (002+) go deeper
  as each phase starts.

## Goals (from the owner's brief, 2026-12-09)

- Lightweight Slack-style chat for teams under 100 people.
- Works when "standard" comms are unavailable: a single Docker image, no mandatory internet or third-party services at runtime, runs on modest hardware and poor networks.
- Efficiency and performance first on the backend: low memory, low CPU, low bandwidth.
- Reliable delivery: no lost, duplicated, or reordered messages, including across reconnects and flaky links.
- Client-agnostic: one documented protocol serving browser, desktop, and terminal (TUI) clients.
- Simplicity is a feature. Anything that doesn't earn its complexity for a sub-100 team is left out.

## Non-goals (for now)

- Voice/video (WebRTC). Deferred; the design leaves room for a signalling channel later.
- Federation between servers, multi-workspace tenancy, enterprise compliance (eDiscovery, DLP, legal hold).
- Horizontal scaling. One process serves the whole team; scale is vertical.

## Feature survey

Compared: Slack, Mattermost, Rocket.Chat, Zulip, Matrix/Element, Discord.

| Feature | Who has it | litecom proposal |
| --- | --- | --- |
| Public / private channels | All | **MVP** |
| Direct messages (1:1) | All | **MVP** |
| Group DMs (up to ~8 people) | Slack, Mattermost, Rocket.Chat, Matrix | **MVP** (same model as DM) |
| Markdown formatting, code blocks | All (Slack uses its own "mrkdwn") | **MVP**, CommonMark subset |
| @mentions, @channel / @here | All | **MVP** |
| Edit and delete own messages | All | **MVP** |
| Emoji reactions | All | **MVP** (cheap, high value) |
| Threads (replies off a parent) | Slack, Mattermost, Rocket.Chat, Matrix; Zulip uses per-message "topics" instead | **MVP**, Slack-style single-level threads |
| "Also send to channel" on thread reply | Slack, Mattermost | v1 |
| Unread tracking, per-channel read markers | All | **MVP** (falls out of the sequence design) |
| Avatars | All | **MVP**, upload or generated identicon |
| Presence (online/away) | All | **MVP**, connection-based only |
| Typing indicators | All | v1 (ephemeral, not persisted) |
| Custom status text / emoji | Slack, Mattermost, Discord | v1 |
| File and image upload | All | v1, local blob store, size-capped |
| Link previews (unfurls) | All | Later, optional; needs outbound internet |
| Full-text search | All | v1 (SQLite FTS5 / Postgres tsvector) |
| Slash commands (`/giphy`, `/me`, `/topic`) | Slack, Mattermost, Rocket.Chat, Discord | **MVP** framework; built-ins + extension commands |
| Incoming webhooks (post to a channel via URL) | Slack, Mattermost, Rocket.Chat, Zulip | **MVP** |
| Outgoing webhooks (keyword/channel triggers) | Mattermost, Rocket.Chat, Zulip, legacy Slack | **MVP** |
| Bot accounts with API tokens | All | v1 |
| Pinned messages | All | v1 |
| Bookmarks / saved items | Slack, Mattermost | Later |
| Channel topic / description | All | **MVP** |
| Notifications: per-channel mute, mention-only | All | **MVP** (server sends signals; clients notify) |
| Desktop / OS push notifications | All | Client-side; Web Push later (needs internet) |
| Mobile push (APNs/FCM) | All | Out of scope (needs internet and vendor accounts) |
| Message retention policy | Slack, Mattermost, Rocket.Chat | v1, per-channel optional |
| Roles: admin / member / guest | All | **MVP**: admin and member; guest later |
| SSO / OIDC | All (often paid tier) | Later, optional; local accounts are the default |
| Reminders, scheduled messages | Slack | Later |
| Huddles / voice rooms | Slack, Discord, Mattermost (Calls) | Deferred (WebRTC) |
| Canvases, lists, workflows | Slack | No (complexity) |
| Polls | Rocket.Chat, Discord, Mattermost plugin | Extension, not core |
| E2E encryption | Matrix, Rocket.Chat | No for v1; TLS in transit, see decisions |
| Federation / shared channels | Matrix, Slack Connect | No |

The **MVP** rows are accepted (decision 0002). Principle: the core is channels, DMs, threads, reactions, edits, mentions, read state, slash commands and webhooks. Everything else is v1 polish or an extension.

## Architecture

```
 clients (web SPA, desktop, TUI, bots)
        │  WebSocket (realtime + commands)      HTTPS REST (history, uploads, admin)
        ▼
 ┌───────────────────────────── litecom server (single process) ─────────────────────────────┐
 │ gateway: auth, sessions, fan-out          │ command router (/giphy, /me, extensions)        │
 │ message pipeline: validate → sequence →   │ webhook dispatcher (outbox, retries, HMAC)      │
 │   persist → fan-out                       │ blob service (avatars, files)                   │
 │ in-memory hub: channel membership, presence, last seq per channel                           │
 ├───────────────────────────────────────────────────────────────────────────────────────────┤
 │ storage interface (Store)                 │ blob interface (BlobStore)                      │
 │   SQLite (default, embedded)              │   local filesystem (default)                    │
 │   PostgreSQL (optional)                   │   S3-compatible (optional)                      │
 └───────────────────────────────────────────────────────────────────────────────────────────┘
```

- **One process, one container.** At under 100 users the whole working set (users, channels, memberships, recent messages) fits in memory. No Redis, no message broker. That removes the most common failure and latency sources.
- **The server serves the web client** as static files from the same image, so a deployment is one container plus a volume.
- **No runtime internet dependency.** Features that need it (`/giphy`, link unfurls, Web Push) are optional extensions that degrade gracefully when offline.

## Protocol

- **Transport:** one WebSocket per client session for realtime events and sending messages; REST for history paging, uploads, admin, and bots. A long-poll/SSE fallback can come later for networks that block WebSockets.
- **Encoding** *(Decided: 0005)*: Protocol Buffers (proto3). The `.proto` files in `protocol/` are the single schema for WebSocket frames and REST bodies. Binary protobuf is the default (WebSocket subprotocol `litecom.v1.proto`, `application/x-protobuf`); the canonical protobuf JSON mapping is available from the same schema for debugging and scripts (`litecom.v1.json`, `application/json`). `permessage-deflate` is negotiable, off by default for small binary frames.
- **Integration surfaces stay JSON:** incoming and outgoing webhooks and HTTP slash-command extensions use Slack-compatible JSON, so existing tooling works unchanged.
- **Spec first:** the `.proto` files plus `protocol/README.md` (message flows, error codes, versioning) are written before clients are built. `buf` lints them and fails CI on breaking changes.

## Reliable delivery and reconciliation

This is the core of the design, and it uses well-understood patterns rather than anything novel:

1. **Client idempotency key.** Every send carries a client-generated `client_msg_id` (UUIDv7). The server stores it with a unique constraint per sender, so retries after a timeout or reconnect never create duplicates; the retry returns the original result.
2. **Server-assigned per-channel sequence.** On persist, each message gets a strictly increasing `seq` within its channel (DMs and threads included, threads reuse the parent channel's sequence). Order is defined by `seq`, never by client clocks.
3. **Persist before ack, ack before fan-out.** The server commits to storage, then acks the sender with `{client_msg_id, id, seq}`, then fans out. A message a client has seen is always durable.
4. **Gap detection.** Clients track the last `seq` per channel. A gap in received events triggers a fetch of the missing range.
5. **Resume on reconnect.** The client sends `{channel: last_seq}` for its channels (or one global cursor, see below); the server replays everything newer. No "catch-up by refetching history".
6. **Edits, deletes, reactions are events too.** They take a sequence number in the same stream (an event log, not just a message table), so reconciliation covers them without special cases. Deletes are tombstones.
7. **Outbox on clients.** Clients keep unsent messages locally and retry with the same `client_msg_id`, showing "sending / sent / failed" states.
8. **Outgoing webhooks via a transactional outbox.** Webhook jobs are written in the same transaction as the message, then delivered with retries, exponential backoff and HMAC signatures. A crash cannot lose or double-trigger a delivery decision (receivers still get at-least-once and should de-dupe on event id).

A per-user global event cursor (one number for "everything I can see") is simpler for clients than per-channel cursors; the trade-off is computing visibility on replay. Recommendation: per-channel `seq` for ordering plus a per-user change cursor for resume.

## Storage abstraction

- `Store` interface covering users, channels, memberships, the event log, read markers, webhooks and the outbox. Two implementations:
  - **SQLite (default, decision 0004):** WAL mode, single writer goroutine/task, FTS5 for search. Ideal for one-box deployments and comfortably handles this team size.
  - **PostgreSQL (optional):** for teams that already run it or want managed backups.
- A shared conformance test suite runs against every implementation, so adding a store (e.g. MySQL) means passing the suite.
- Schema migrations embedded and applied on start.
- `BlobStore` for avatars and files: local volume by default, S3-compatible optional. Avatars resized server-side to fixed sizes on upload.

## Extensions and integrations

- **Slash commands:** built-in handlers (`/me`, `/topic`, `/invite`, `/leave`, `/mute`) plus registered commands. An extension command is an HTTP endpoint (Slack/Mattermost-style) that receives the command and replies with a message, an ephemeral response, or nothing. `/giphy` ships as an optional built-in extension that needs a Giphy API key and internet.
- **Incoming webhooks:** per-channel secret URL; accepts a Slack-compatible JSON payload (`text`, `username`, `icon_url`) so existing tooling works unchanged.
- **Outgoing webhooks:** trigger on channel and/or keyword prefix; signed POST; the response can post back into the channel.
- **Bots:** bot users with API tokens use the same WebSocket/REST protocol as clients.
- In-process plugins (WASM etc.) are deliberately out of scope; HTTP extensions keep the core small and language-neutral.

## Security

- Local accounts with Argon2id passwords; admin invites via one-time links. Optional OIDC later.
- Session tokens (opaque, server-stored, revocable) for clients; scoped API tokens for bots.
- TLS: terminate in the container (bring your own cert, or self-signed on first boot) or behind a reverse proxy.
- Rate limits per session for sends and commands.
- Markdown is rendered client-side from a safe subset; no raw HTML.

## Deployment

- One image, one port, one volume (`/data`: SQLite DB, blobs, config). Configuration by env vars and an optional file.
- Health and readiness endpoints; Prometheus-style metrics endpoint (optional, off by default).
- Backup: SQLite online backup to `/data/backups` on a schedule; documented restore.
- Target footprint: image under ~30 MB, idle RSS under ~50 MB, sub-millisecond in-process fan-out for a 100-member channel.

## Proposed repository layout

```
litecom/
  cmd/litecomd/  server entry point (decision 0001)
  internal/      server packages: store, sqlite store, HTTP/WebSocket server
  protocol/      .proto schema and delivery rules (decision 0005)
  gen/           generated Go protocol code
  web/           browser client (served by the server)
  tui/           terminal client
  docs/          developer and operator documentation
  Dockerfile
```

One Go module at the root rather than a `server/` module, so a Go TUI can share the generated
protocol package (changed during phase 0, 2026-12-09).

Clients live under `clients/` (decision 0013): web (Vue 3), a Capacitor mobile app wrapping the web build, a Go TUI, and a native Avalonia desktop client instead of a Tauri wrapper.

## Roadmap (proposed)

| Phase | Content | Exit criterion |
|---|---|---|
| 0 | Protocol spec (`.proto` files in `protocol/`, `buf` lint), Go module skeleton, `Store` interface and conformance suite, SQLite store, Dockerfile, CI | Container starts, health check passes, conformance suite green on SQLite |
| 1 | Accounts, sessions, channels, DMs, send/edit/delete, sequencing, resume and gap fill, read markers, presence | Two scripted clients exchange messages across forced disconnects with no loss, duplicates or reordering. **Done 2026-12-10** (plan 002 §12) |
| 2 | Threads, reactions, mentions, markdown, avatars, slash-command framework, incoming and outgoing webhooks | MVP feature table complete at the protocol level. **Done 2026-12-10** (plan 003 §11) |
| 3 | Web client (MVP surface) | Team can use it day to day in a browser |
| 4 | TUI client, PostgreSQL store, v1 features (files, search, bots, pins) | As listed |
| Later | Desktop wrapper, voice (WebRTC), OIDC | Each gets its own plan |

Measured at the end of phase 0 (2026-12-09): image 13.7 MB, idle memory 5.8 MiB. A durable
append (idempotency check, sequence, insert, fsync) costs about 5.5 ms on Linux in Docker on WSL2,
so one writer sustains roughly 180 messages a second, well above a small team's peak. If that ever
binds, group commit (several appends per transaction and fsync) is the lever, without weakening the
ack-after-durable rule.

Reliability (phase 1) is proven with a fault-injection test harness before any client UI is built.
