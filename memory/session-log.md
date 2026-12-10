# Session log

Append-only, dated handoff log so continuity travels with the repository across machines.
**Newest entry first.** Each entry: what was done, decisions, what is next, environment notes.
Distil the session; never paste raw transcripts, credentials or real data.

> New machine: clone, then follow `memory/project-state.md` → "▶ Start here".

## 2026-12-10 (evening): Calls plan and signalling (6a)

- **Owner:** voice and video calls before any other client. Plan 006 written; owner took the
  defaults for Q-70 (every call through an SFU in `litecomd` on Pion), Q-72 (DMs ring, channels
  do not), Q-75 (call history as events, missed call counts as a mention) and Q-77 (any member
  may start a call): decision 0015.
- **PR #23 (6a), merged:** `calls.proto`, call lifecycle in `internal/chat/calls.go` (one call
  per channel and per user, 30 s ring, 30 s reconnect grace, moves between devices), an
  `active_calls` table changed with its event so stops and crashes end calls as server restarts,
  Go client call API with automatic rejoin, calls in the harness workload,
  `LITECOM_CALLS` and `LITECOM_CALL_MAX_PARTICIPANTS`. No media yet; web unchanged.
- **Choices beyond the plan** (owner told, not yet confirmed): a caller hanging up before an
  answer is a missed call; in a group DM a decline only stops that person's ring (all declining
  ends it as declined); group DM calls survive the caller leaving; a crash-ended call has no
  participants and duration 0.
- **Gotcha:** Python on this machine writes CRLF in text mode and some working-tree files are
  CRLF, so string replaces silently missed twice; assert on every replace and write with
  `newline='\n'`.
- **PR #24 (6b), merged:** Pion SFU in `internal/rtc` forwarding audio (ICE-lite, one UDP
  port, ICE-TCP fallback on 8081, public addresses limited to their families, active speakers
  from audio levels); `RtcSignal` with server-only offers and client `connect`; `rtctest` Pion
  client; end-to-end test through the gateway. Image 25.2 MB, idle 8.4 MiB.
- **Found:** Pion's address rewrite plus ICE-TCP looked broken on loopback (the rewritten base
  no longer matched the incoming connection); real NAT should be fine but Docker NAT is untested.
  A dual-stack socket made Pion offer IPv6 regardless of network types.
- **Next:** 6c, web voice calls (ring, accept, group join, mute, devices, collapsed bar).

## 2026-12-11: v1 plan, typing and status, files

- **Owner:** continue with v1; plan 005 written (Q-60 to Q-65 on defaults).
- **PR #14 (5a):** typing indicators, custom status with expiry, "also send to channel".
- **PR #15 (5b):** uploads with server-sniffed types, previews, atomic single attachment,
  member-only downloads served safely, a cleanup sweep, and web attach/drag/paste.
- **Process slip, caught:** a chained shell command skipped the 5a commit when `gofmt` failed, and
  a CI pass from `main` was briefly taken as the PR's. Nothing was merged wrongly; now a fail-fast
  ship script checks the PR's own head SHA.
- **Then (same day):** #16 search (FTS5 in the event transaction, backfill, safe query quoting;
  checked in Chrome), #17 pins and thread follow/unread, #18 bot accounts and `response_url`,
  #19 retention (in-place expiry through the sequencer). v1 complete.
- **Not checked by hand:** uploads, pins/threads panels, bots, retention in a real browser.
- **Browser check (same day, PR #20):** two users on separate origins (localhost and 127.0.0.1).
  Found and fixed: new accounts showed as "Unknown" (now broadcast as `UserUpdated`); opening a
  thread before replying stopped auto-follow (follow rows gained an "undecided" state). Owner
  asked for a default `#general` everyone is in and cannot leave, and the channel controls moved
  into a toolbar beside search with a labelled Pinned button. All shipped in #20.
- **Then:** #21 channel name and topic moved into the toolbar beside search (and the web test
  setup now waits for `/healthz`: the setup token is logged before the listener opens). #22: the
  file sweep never deleted blobs (`os.Remove` on a non-empty directory); fixed, file store sharded
  as `files/<2 hex>/<id>/`, upload writes the record before the blobs, sweep drains its backlog.
- **Next:** owner's choice; the parked clients (TUI, Avalonia, Capacitor) are the open track.

## 2026-12-10 (late night): Rich editor

- **Owner:** parked the other clients; asked how clients find the server (answer: the web client is
  served by `litecomd`, so the browser just opens the server's URL; only non-browser clients will
  need a server address setting); chose a format-as-you-type editor over a toolbar (decision 0014).
- **PR #13:**
  - a Tiptap editor converting to and from Markdown, with round-trip tests;
  - backslash escapes and `---` dividers in the subset;
  - the server ignores escaped `\@mentions`;
  - the chat screen is split into its own download, and the bundle budget raised to 250 KiB.
- **Found in a Chrome check:** after a page load the restored channel never loaded (it asked before
  the connection was up); fixed.
- **Next:** v1 items when the owner wants them.

## 2026-12-10 (night): Web client

- **Owner:** Vue 3 (decision 0012); group clients for future TUI, Avalonia desktop and Capacitor
  mobile apps (decision 0013, which replaces the Tauri idea). Q-42 (TUI language) stays open with a
  Go default.
- **PR #9 (3a):** `clients/` layout, the Go client moved to `clients/go/client`, Vite scaffold,
  TypeScript protocol generation, embedded serving with CSP and caching, Docker Node stage, CI web
  job with a bundle budget.
- **PR #10 (3b):** the TypeScript core, and `Hello.skip_replay` for fresh page loads. Fixed: a sent
  message vanished between its ack and its event; the test setup's timer held Vitest open for 10 s.
- **PR #11 (3c):** the screens. A manual Chrome run found the composer unfocused on open and hover
  actions clipped in the thread panel; both fixed.
- **PR #12 (3d):** passkeys (tested with a software authenticator) and the admin integrations
  dialog. Neither has been tried in a real browser with a real authenticator.
- **Next:** the owner tries passkeys over HTTPS; then plans for mobile, TUI, desktop or v1.

## 2026-12-10 (evening): Phase 2 built and merged

- **Owner:** Slack-style threads (decision 0011), "continue": plan 003 written and phase 2 built
  in the same way as phase 1, each PR merged after CI.
- **PR #5 (2a):** threads, reactions, mentions with unread counts, notification levels.
- **PR #6 (2b):** profiles, avatars (crop, resize, identicons), blob store.
- **PR #7 (2c):** slash commands, optional `/giphy`, signed extension commands.
- **PR #8 (2d):** bot users, incoming webhooks (Slack dialect), outgoing webhooks via a
  transactional outbox with retries; harness covers them under faults.
- **Found and fixed:** a client stall that only CI's slower runner exposed (four stall paths, close
  code 4001 for bad sessions); duplicate reactions misreported; blob keys allowed `..`; idle memory
  28 MiB from an eager Argon2 decoy hash (now lazy, 6.9 MiB); the harness stopping faults on a
  timer so slow runners proved less (now runs faults until all sends are acked).
- **One unexplained race report** (2a, seen once, not reproduced in 25+ runs); a likely test-only
  cause was fixed.
- **Next:** plan 004, the web client (Q-40 framework).

## 2026-12-10 (later): Phase 1 built and merged

- **Owner:** "merge the PRs and continue": build phase 1 and merge each PR after CI.
- **PR #2 (1a):** setup token, invites (email optional), password sign-in, sessions, REST codec,
  optional TLS. Setup token kept in memory (new each start) rather than in the store.
- **PR #3 (1b):** gateway, sequencer, hub, channels and DMs, edit/delete rules, resume without a
  race, read markers, presence, logout closing connections. Membership and channel changes are
  applied in the same transaction as their event (`store.NewEvent.Change`).
- **PR #4 (1c):** Go client package, fault-injection harness, fan-out benchmark.
- **Harness findings (fixed):** a retried edit or delete whose ack was lost failed validation
  instead of returning its original ack; rate-limit rejections let later sends overtake earlier
  ones (sends are now paced). Two earlier test-only failures were test bugs, not server bugs.
- **Checks:** 20/20 harness seeds; all tests clean under `-race` in a Linux container (the Windows
  machine has no cgo for `-race`); a de-duplication mutation makes the harness fail.
- **Next:** plan 003 (phase 2).
- **Environment:** run `-race` via `wsl docker run golang:1.27-alpine` with `build-base`.

## 2026-12-10: Phase 0 merged, phase 1 planned

- **Owner:** confirmed CI is GitHub Actions (already so, decision 0006); approved merging PR #1
  and starting the phase 1 plan.
- **Merged** PR #1 to `main` with a merge commit; branch deleted; tests pass on `main`.
- **Plan 002** (proposed): first admin by setup URL, invite links, Argon2id, hashed session
  tokens; WebSocket gateway that drops slow connections rather than waiting (safe because clients
  resume); one sequencer so publish order equals `pos` order; register-then-replay resume with no
  race; `Welcome.memberships` authoritative; a Go client package and a fault-injection harness as
  the exit test.
- **Owner answers:** Q-12 seq plus pos (0008); Q-21 TLS only (0009); accounts (0010): admin
  seeded via the logs, invite links emailed to recipients who set a password or passkey, SSO
  later because central accounts are a risk in an outage; defaults for Q-25 to Q-27.
- **Interpretation recorded in 0010:** email is optional because it may be down in an outage
  (admins can copy the link); passkeys need HTTPS with a trusted certificate and a domain, so
  passwords stay available, and passkeys land with the web client in phase 3. New Q-28.
- **Next:** PR 1a (auth and store additions).

## 2026-12-09 (evening): Phase 0 skeleton

- **Owner:** install Go; SQLite as the default store; an efficient wire format such as MessagePack
  or protobuf; then "continue with the defaults" for the phase 0 questions.
- **Decisions:** 0004 SQLite, 0005 protobuf (chosen over MessagePack for one schema across
  clients), 0006 CI, 0007 footprint and hardware.
- **Built on `feat/phase-0-skeleton` (PR #1, not merged):** protocol schema, storage interface and
  conformance suite, SQLite store, `litecomd`, Dockerfile, CI, docs, third-party notices.
- **Layout change from plan 001:** one Go module at the root instead of `server/`, so a Go TUI can
  share the generated protocol package. `buf` is pinned in a separate `tools/` module;
  `protoc-gen-go` is a tool of the main module so it matches the runtime.
- **Findings:**
  - Adding `protoc-gen-go@latest` to the tools module downgraded buf's prerelease protobuf
    dependency and broke buf's build; hence the split above.
  - Durable append is fsync-bound (5.5 ms on Linux in Docker); the cgo driver was 6% faster,
    not worth cgo. Group commit is the lever if throughput ever matters.
- **Next:** owner merges PR #1; then plan 002 for phase 1.
- **Environment:** Go 1.27.4 on Windows; images build in WSL2 Docker.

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
- **Environment:** Go 1.27.4 installed with winget.
