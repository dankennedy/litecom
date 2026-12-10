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

- **Phases 0 to 2 complete** (2026-12-10; PRs #1 to #8 merged). The MVP feature table of plan 001
  is complete at the protocol level:
  - accounts (setup URL, invites, passwords, sessions), channels and DMs, post/edit/delete,
    resume and gap fill, read markers, presence (phases 0 and 1, plan 002);
  - threads, reactions, mentions with unread counts, notification levels, profiles and avatars,
    slash commands with `/giphy` and signed extension commands, incoming and outgoing webhooks with
    a transactional outbox (phase 2, plan 003).
- **Proof:** `internal/harness` runs 20 clients plus an outgoing webhook through hundreds of
  connection cuts, lost acks and two restarts per run: exactly-once in-order delivery to clients,
  at-least-once to webhooks. CI runs it under `-race`.
- **Measured:** image 17.5 MB; idle memory 6.9 MiB; durable append about 5.5 ms on Linux; fan-out
  to 100 members 15 µs.
- **Decided:** 0001 to 0011; open questions with defaults in [questions/](../questions/README.md).
- **Not yet:** any UI. The server is usable through the API, the Go client and webhooks only.

## Branches

- `main` only. Phase PRs merge with merge commits once CI passes, as the owner asked for phases 1
  and 2 (2026-12-10).

## Next

1. Phase 3, the web client (plan 004 to write): Vue 3 or Svelte (Q-40), served by the server,
   passkeys (decision 0010), markdown rendering, avatars via authenticated fetch.
2. v1 items deferred in plan 003 §10: file uploads, search, pins, bots with API tokens, thread
   follow and unread, delayed command responses.

## Environment notes

- Development machine: Windows 11 with Go 1.27.4 (installed with winget on 2026-12-09, in
  `C:\Program Files\Go\bin`; shells opened before the install need restarting to see it on PATH).
- Docker runs inside WSL2 on the development machine, not on the Windows host.
- `gh` on this machine has two logins; use `gh auth token --user dankennedy` for this repo.
