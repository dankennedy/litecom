# Project state

Machine-portable state of play for humans and agents. Update whenever it changes; use absolute
dates.

**Last updated:** 2026-12-10

## ▶ Start here

1. Run `/catch-up`, or read `AGENTS.md`, then this file, then the newest entry of
   [session-log.md](./session-log.md).
2. Check [questions/README.md](../questions/README.md) for anything marked *now* or *phase 0*.
3. Commit with the personal identity in the repo's local git config (decision 0003). Remote:
   public `dankennedy/litecom`.

## Where things are

- **Phase 1 complete** (2026-12-10; PRs #2, #3, #4 merged at the owner's instruction), on top of
  phase 0 (PR #1):
  - Accounts (decision 0010): setup URL in the logs, invites with optional SMTP email, Argon2id
    passwords, 30-day sliding sessions, login rate limits; optional built-in TLS.
  - Realtime: WebSocket gateway, sequencer, channels (public, private, direct), post, edit and
    delete, resume and gap fill, read markers, presence, paced sends.
  - `client/` Go client; `internal/harness` fault-injection test (20 clients, connection cuts,
    lost acks, restarts): every send exactly once, every client log equal to the server's.
  - Details and measurements: [plan 002 §12](../plans/002-phase-1-messaging.md).
- **Measured:** image 13.7 MB, idle memory 5.8 MiB (phase 0); durable append about 5.5 ms on Linux;
  fan-out to 100 members 15 µs.
- **Decided:** 0001 to 0011; see [decisions/](../decisions/README.md).
- **Not yet:** threads, reactions, mentions, slash commands, webhooks, avatars (phase 2); any UI
  (web client is phase 3). The server is usable only through the API or the Go client.

## Branches

- `main` only. Phase PRs merge with merge commits once CI passes; the owner authorised merging
  the phase 1 PRs on 2026-12-10.

## Next

1. Phase 2 per [plan 003](../plans/003-phase-2-conversation-features.md) (accepted 2026-12-10), in
   four PRs: 2a threads, reactions, mentions; 2b avatars; 2c slash commands; 2d webhooks. The
   owner asked to continue in the phase 1 way of working (build, merge each PR after CI).
2. Phase 3 web client follows; passkeys land with it (decision 0010).

## Environment notes

- Development machine: Windows 11 with Go 1.27.4 (installed with winget on 2026-12-09, in
  `C:\Program Files\Go\bin`; shells opened before the install need restarting to see it on PATH).
- Docker runs inside WSL2 on the development machine, not on the Windows host.
- `gh` on this machine has two logins; use `gh auth token --user dankennedy` for this repo.
