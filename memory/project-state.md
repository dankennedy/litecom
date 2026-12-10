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
      integrations dialog;
    - a format-as-you-type editor (decision 0014, PR #13) that still sends Markdown, with escapes
      and `---` dividers added to the subset.
- **Manually checked in Chrome** (2026-12-10) against a local server:
  - setup, channel creation, Markdown, `/me`, a reaction and a thread reply;
  - an outage while sending: the message was delivered once after the restart.
- **Proof:** `internal/harness` (exactly-once to clients, at-least-once to webhooks, under faults);
  the web core is tested against a real `litecomd` in CI.
- **Measured:** image 17.6 MB; idle memory 6.9 MiB; web bundle 212 KiB gzipped (budget 250, decision
  0014): sign-in screen about 35 KiB, chat screen with the editor 178 KiB loaded separately.
- **Decided:** 0001 to 0015. Other clients (mobile, TUI, desktop) are parked at the owner's request
  (2026-12-10) until calls are done.
- **Calls ([plan 006](../plans/006-voice-and-video-calls.md), decision 0015):** 6a merged
  (PR #23, 2026-12-10): signalling, ringing, history and restart handling. 6b merged (PR #24,
  2026-12-10): Pion SFU forwarding audio. Next 6c (web UI).
- **Measured (6b):** image 25.2 MB, idle memory 8.4 MiB.

## Branches

- `main` only. PRs merge with merge commits once CI passes, as the owner asked (2026-12-10).

## Next

1. **Calls 6c:** web voice calls: call button, ringing toast, accept and decline, group join,
   mute, device choice, collapsed call bar; Chrome check with fake devices.
2. Owner: try passkeys with a real authenticator (needs HTTPS and a domain) and the integrations
   dialog in a browser; neither has been checked by hand.
3. **v1 complete** per [plan 005](../plans/005-v1-features.md) (PRs #14 to #19, 2026-12-11):
   typing, custom status, also-in-channel, files, search, pins, thread follow and unread, bot
   accounts, `response_url`, retention. Checked in a browser 2026-12-10 (PR #20 fixed what that
   found and added the default `#general`). Not yet tried: passkeys with a real authenticator. Mobile, TUI and desktop clients are parked. Remaining "later"
   items from plan 001: link previews (need internet), OIDC, voice.

## Working notes

- Ship PRs with a fail-fast script (commit, push, create PR, wait for CI on the PR's own head
  commit). On 2026-12-11 a chained command silently skipped a commit after `gofmt` failed and a CI
  result from `main` was mistaken for the PR's; always check the PR exists and CI's head SHA.

## Environment notes

- Development machine: Windows 11 with Go 1.27.4 (installed with winget on 2026-12-09, in
  `C:\Program Files\Go\bin`; shells opened before the install need restarting to see it on PATH).
- Docker runs inside WSL2 on the development machine, not on the Windows host.
- `gh` on this machine has two logins; use `gh auth token --user dankennedy` for this repo.
