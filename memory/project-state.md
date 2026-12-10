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

- **Phases 0 to 3 complete** (2026-12-10; PRs #1 to #12 merged):
  - server: accounts, channels, DMs, threads, reactions, mentions, avatars, slash commands,
    webhooks (plans 002, 003);
  - clients grouped under `clients/` (decision 0013); Go client library at `clients/go/client`;
  - `clients/web` (Vue 3, decision 0012), served by `litecomd`:
    - a TypeScript core with outbox persistence, history paging and live threads;
    - screens for sign-in, setup, invites, channels, DMs, messages, threads, reactions, profile
      and notifications;
    - passkeys (enabled only when `LITECOM_PUBLIC_URL` names a domain) and an admin
      integrations dialog.
- **Manually checked in Chrome** (2026-12-10) against a local server:
  - setup, channel creation, Markdown, `/me`, a reaction and a thread reply;
  - an outage while sending: the message was delivered once after the restart.
- **Proof:** `internal/harness` (exactly-once to clients, at-least-once to webhooks, under faults);
  the web core is tested against a real `litecomd` in CI.
- **Measured:** image 17.6 MB; idle memory 6.9 MiB; web bundle 76.8 KiB gzipped (budget 150).
- **Decided:** 0001 to 0013.

## Branches

- `main` only. PRs merge with merge commits once CI passes, as the owner asked (2026-12-10).

## Next

1. Owner: try passkeys with a real authenticator (needs HTTPS and a domain) and the integrations
   dialog in a browser; neither has been checked by hand.
2. Next phases, each needing a plan: the Capacitor mobile app (`clients/mobile`), the TUI
   (`clients/tui`, Q-42), the Avalonia desktop client, and the v1 items in plan 003 §10 (files,
   search, pins, bot tokens, thread follow).

## Environment notes

- Development machine: Windows 11 with Go 1.27.4 (installed with winget on 2026-12-09, in
  `C:\Program Files\Go\bin`; shells opened before the install need restarting to see it on PATH).
- Docker runs inside WSL2 on the development machine, not on the Windows host.
- `gh` on this machine has two logins; use `gh auth token --user dankennedy` for this repo.
