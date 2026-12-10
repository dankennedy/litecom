# 002: Phase 1, messaging core

- **Status:** Accepted (2026-12-10): decisions 0008, 0009, 0010; Q-27 answered. **Implemented**
  2026-12-10 in PRs #2 (1a), #3 (1b) and #4 (1c); exit criterion met (§12).
- **Scope:** phase 1 of plan 001: accounts and sessions, the WebSocket gateway, channels and
  direct messages, sending with acks, fan-out, resume and gap fill, read markers, presence, and
  the fault-injection harness that proves the delivery guarantees. Threads, reactions, mentions,
  slash commands, webhooks and avatars are phase 2.
- **Exit criterion (plan 001):** scripted clients exchange messages across forced disconnects
  and server restarts with no loss, duplicates or reordering.

## 1. Accounts and sessions

- **First admin** (decision 0010): on first start with no users, the server logs a one-time setup
  URL with a random token (valid 24 hours). Opening it creates the admin account. Nothing is
  configured through environment passwords, which would linger in container definitions.
- **Joining** (decision 0010): admins create an invite for an email address (random token, 7-day
  expiry, single use). If SMTP is configured (`LITECOM_SMTP_*`) the server emails the link;
  the admin can always copy it instead, because email may be down in an outage. The recipient
  opens the link, chooses a username and password, and is signed in. There is no open sign-up.
- **Passkeys** (decision 0010) arrive with the web client in phase 3; phase 1 is password only.
- **Passwords:** Argon2id (`golang.org/x/crypto/argon2`), 19 MiB memory, 2 iterations,
  parallelism 1 (the OWASP baseline), so concurrent logins stay inside the 512 MB minimum
  (decision 0007). Logins are rate limited per username and per address.
- **TLS** (decision 0009): optional `LITECOM_TLS_CERT` and `LITECOM_TLS_KEY`; without them the
  server speaks plain HTTP and logs a warning that it expects a TLS-terminating proxy.
- **Sessions:** a 32-byte random token returned once; the store keeps only its SHA-256. Tokens
  expire after 30 days without use (decision 0010). Logout deletes the session and closes its connections.
- **Transport:** REST under `/v1/auth/` (setup, login, register with invite, logout), using
  protobuf or JSON per plan 001. The WebSocket carries the token in `Hello`, not the URL, so it
  never appears in access logs, and browsers need no custom headers.

## 2. Gateway

- `GET /v1/ws` upgrades with `github.com/coder/websocket` (ISC licence; context-aware, supports
  compression), negotiating `litecom.v1.proto` or `litecom.v1.json`.
- The client must send `Hello` within 10 seconds or the connection closes.
- Each connection has a reader goroutine and a writer goroutine with a bounded outbound queue
  (1,024 frames). **A connection whose queue fills is closed, never waited on.** This keeps one
  slow client from stalling everyone, and it is safe because the client resumes from its last
  `pos` and loses nothing.
- WebSocket pings every 30 seconds; two missed pongs close the connection.
- Limits: 64 KiB per frame, message text up to 16 KiB (Q-27, 2026-12-10), sends paced per
  connection (token bucket, 10 per second, burst 20). Sends over the rate wait rather than being
  rejected: rejecting one and accepting the next let a client's messages overtake each other on
  retry, which the harness caught (§12).

## 3. The sequencer: append, ack and fan-out in one order

All writes that create events (sends, membership changes, channel updates) go through one
sequencer goroutine. For each request it validates, calls `AppendEvent`, then hands the event to
the hub, then acks the sender.

This matters because the store already serialises writes, but if each connection published its
own event after the store returned, two senders could publish out of order. Clients would see seq
6 before 5, fetch the "gap", then receive 5 again. One sequencer keeps publish order equal to
`pos` order at no cost in throughput, since the store is single-writer anyway.

Validation in phase 1:

- the author is a member of the channel;
- `MessageEdited` and `MessageDeleted` target an existing message by the same author (admins may
  delete any message);
- text is non-empty, valid UTF-8 and within the size limit.

## 4. Hub and fan-out

- In memory: channel id to member user ids, and user id to live connections. Loaded from the
  store at start and updated by the sequencer on membership changes.
- Publishing an event enqueues one pre-encoded frame per member connection. The event is encoded
  once per encoding in use, not once per recipient.
- Target from decision 0007: under 1 ms to fan out one message to a 100-member channel, measured
  by a benchmark.

## 5. Resume without a race

On `Hello` the gateway:

1. authenticates the token;
2. registers the connection with the hub, which starts queueing live events for it;
3. reads `head_pos` and the user's memberships, and sends `Welcome`;
4. replays `EventsSince(resume_after_pos)` in batches up to `head_pos`;
5. sends the queued live events, skipping any with `pos <= head_pos`.

Registering before reading `head_pos` means no event can fall between the replay and the live
stream. Skipping by `pos` removes the overlap.

`Welcome.memberships` is authoritative: a client drops local channels that are not listed. That
covers removal from a channel while offline, whose `MemberLeft` event the user can no longer
read.

If a client is so far behind that replay would exceed 10,000 events, `Welcome` says so (a new
`resume_truncated` field) and the client resets that channel's history to the latest page instead
of replaying everything.

## 6. Channels and direct messages

New `ClientFrame` kinds (compatible additions to `litecom.v1`):

- `CreateChannel` (public or private, name, topic);
- `JoinChannel` (public only), `LeaveChannel`, `AddMembers` (private channels: any member;
  public: anyone);
- `OpenDirect` (a set of up to 8 users): finds or creates the direct channel for exactly that
  set. The store gains a unique key on the sorted member set so concurrent opens cannot create two;
- `ListChannels` (public directory) and `ListUsers`.

Membership changes are events (`MemberJoined`, `MemberLeft`), so other members see them in order
with messages.

## 7. Read markers and presence

- `MarkRead` goes through the store's forward-only marker; the effective `ReadMarker` is pushed
  to all the user's connections, so reading on one device clears unread state on the others.
- Presence is online while a user has at least one connection, with a 30-second grace period on
  disconnect so a reconnect does not flap. `SetPresence` lets a client mark itself away when idle.
  Changes are broadcast to every connected user, which is cheap below 100 users.

## 8. Go client package and fault-injection harness

- `client/` (importable, not internal): a Go client that implements the protocol rules: outbox
  with retries by `client_msg_id`, per-channel `seq` tracking, gap fill, resume by `pos`, read
  markers. The phase 4 TUI and bots build on it, so the harness tests real client code.
- **Harness** (`internal/harness`, run in CI): an in-process server, a TCP proxy that can cut
  connections at random points (including between commit and ack), and 20 scripted clients
  sending messages, edits and deletes across several channels and DMs. Runs also restart the
  server, reopening the same database. At the end:
  - every `client_msg_id` a client sent appears exactly once in the store;
  - every client's local log of every channel it belongs to equals the store's log (same seqs,
    same order, nothing missing);
  - every channel's seqs are contiguous.
- A test-only fault hook in the sequencer (after commit, before ack) forces the "ack lost" case,
  whose retry must come back as `duplicate = true`.
- The harness runs with a fixed seed in CI and with random seeds locally (`-seed`), logging the
  seed so any failure replays exactly.

## 9. Store additions

All with conformance tests: users gain an optional email address; invites (email, create,
consume once, expiry), creating the first user atomically (the setup token itself is held in
memory, and each start issues a new one),
session last-used time and expiry, direct channel lookup by member set, public channel directory,
and an event lookup by `(channel, seq)` for edit and delete validation.

## 10. Delivery order (three PRs)

| PR | Content |
|---|---|
| 1a | Protocol additions, store additions, auth REST (setup, invites, login, logout) |
| 1b | Gateway, sequencer, hub, send and ack, fetch, resume, channels and DMs, read markers, presence |
| 1c | Go client package, fault-injection harness, fan-out benchmark; phase 1 exit check |

## 11. Decisions

Q-12 (decision 0008), Q-21 (0009), Q-22, Q-25 and Q-26 (0010) and Q-27 were answered on
2026-12-10. The only phase 1 outbound dependency is optional SMTP for invite emails.

## 12. Outcome (2026-12-10)

- The harness (`internal/harness`) runs 20 clients posting, editing and deleting across 3 public
  channels and 20 direct channels (about 510 sends) while a proxy cuts connections every ~60 ms,
  every connection is cut after 3% of commits (lost acks), and the server restarts twice. Every
  send is stored exactly once and every client's log equals the server's. 20 of 20 seeds pass,
  and it is clean under `-race`.
- A mutation check (server de-duplication disabled) makes it fail, so it detects what it claims to.
- It found two real bugs, both fixed before merge:
  1. Retrying a delete or edit whose ack was lost failed validation (the target was already
     deleted) instead of returning the original ack. The server now checks for a stored event
     with the same `client_msg_id` before validating.
  2. Rate-limit rejections let later sends overtake earlier ones. Sends are now paced, and the
     client never sends past a send waiting to retry.
- Fan-out to a 100-member channel: 15 µs (binary only) and 45 µs (half the clients on JSON),
  against the 1 ms target.
- Replay batches now carry the Hello's `request_id` and always end with a `more = false` batch, so
  clients know when the replay ends.
