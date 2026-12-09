# litecom

> Read by every AI coding agent working in this repository. `CLAUDE.md` imports this file, so
> keep the guidance here and nowhere else. Detail lives in the linked files, not here.

## What this repository is

A lightweight, self-hosted, Slack-style team chat for teams of under 100 people, built to keep
working where standard comms channels are unavailable. Channels, direct messages, threads,
markdown, slash-command extensions and webhooks, served by one Go process in one Docker image with
pluggable storage. Separate clients (browser, desktop, terminal) speak one documented protocol.

**Efficiency and reliable delivery are primary features**, not polish: memory, CPU and bandwidth
are measured, and no message may be lost, duplicated or reordered across reconnects (see
[plans/001-architecture-and-roadmap.md](./plans/001-architecture-and-roadmap.md)).

Personal project of the owner, hosted publicly under the personal GitHub account `dankennedy`
(decision 0003). Organisation conventions that an agent may load from elsewhere on a development
machine (on branches, deployment or cloud access) do not apply here unless this file says so.

## Start here (new session or another machine)

Run `/catch-up` (Claude Code; defined in `.claude/commands/catch-up.md`), or read in order:

1. This file.
2. [memory/project-state.md](./memory/project-state.md): state of play and the next step.
3. [memory/session-log.md](./memory/session-log.md): newest entry first; what the last session did.
4. [decisions/](./decisions/README.md): accepted decisions (ADRs).
5. [questions/README.md](./questions/README.md): open questions, marked by when they block.
6. [plans/](./plans/README.md) and [designs/](./designs/README.md) as the task needs.

## Repository map

| Path | Purpose |
|---|---|
| `plans/` | Proposed designs and sequencing, one numbered file per topic. |
| `designs/` | UI, interaction and protocol designs: layouts, behaviours, mockups. |
| `decisions/` | Architecture decision records, one numbered file per decision. Accepted ones are binding. |
| `questions/` | Open questions for the owner; answered ones become decisions. |
| `memory/` | Machine-portable continuity: `project-state.md` and the dated `session-log.md`. |
| `tmp/` | Gitignored scratch (logs, output, experiments). Never committed. |

No code exists yet. The proposed layout (`server/`, `web/`, `tui/`, `protocol/`, `docs/`) is in
plan 001; update this map as each part is created.

## Build, run, test

Not yet applicable. Requires Go (version to be pinned in `server/go.mod` when the module is
created) and Docker.

## Engineering rules

- **Stack:** Go for the server (decision 0001). Use the latest stable Go and dependency versions;
  a dependency held below latest carries a comment saying why. Prefer the standard library;
  every third-party dependency must earn its place and goes in `THIRD-PARTY-NOTICES.md`.
- **No runtime internet dependency.** Anything needing the internet (`/giphy`, link previews,
  push) is an optional extension that degrades cleanly when offline.
- **Delivery guarantees are non-negotiable.** Changes to the message pipeline, sequencing, resume
  or the webhook outbox need a test that proves no loss, duplication or reordering, including
  under injected faults.
- **Measure, don't guess.** Changes on a hot path (fan-out, persistence, serialisation) state their
  effect, with a Go benchmark where practical.
- **Storage behind interfaces.** Every `Store` implementation passes the shared conformance suite.
- **Protocol first.** Client-visible changes update `protocol/` (spec and schemas) in the same
  change, with a version bump when incompatible.
- **Tests:** prefer tests that exercise real behaviour (real SQLite, real WebSocket connections)
  over mocks.
- **Secrets:** never commit credentials, tokens or real chat data. Fixtures use synthetic data only.
  This repository is public.
- **Comments** explain why, not what; no development history in code.
- **No AI attribution** in commits, PRs or docs.

## Git workflow

- Remote: public `dankennedy/litecom` (decision 0003). Commit with the personal identity in the
  repository's local git config; check `git config user.email` first.
- Default branch `main`. Work on `<type>/<short-description>` branches and merge via PR;
  Conventional Commits (`feat(server): ...`, `docs(plans): ...`).
- Documentation-only commits (`plans/`, `designs/`, `decisions/`, `questions/`, `memory/`,
  `docs/`, and root `*.md`) may go straight to `main`. Anything touching code, build files, CI or
  `.claude/` goes through a branch, merged when the owner says so.
- `gh` on the development machine has two logins; use `gh auth token --user dankennedy` for this
  repository.

## Session continuity (works across machines)

Everything needed to resume lives in the repo, never only in a local chat transcript.

- At the **start** of a session: `/catch-up` (or the reading order above).
- At the **end** of a working session: add a dated entry at the top of
  [memory/session-log.md](./memory/session-log.md) (what was done, decisions, what is next,
  environment notes) and update [memory/project-state.md](./memory/project-state.md).
- When a decision is made, add or update a file in `decisions/`. When a question needs the
  owner, add it to `questions/README.md`. Use absolute dates (2026-12-09), never "today".
- Do not commit raw transcripts, hostnames, credentials or real chat content; distil.
