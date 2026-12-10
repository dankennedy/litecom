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
| `cmd/litecomd` | Server entry point: configuration from the environment, HTTP server, graceful shutdown, `healthcheck` subcommand. |
| `internal/server` | HTTP routes and the REST codec (protobuf or JSON). |
| `internal/auth` | Accounts and sessions: setup token, invites, Argon2id passwords, sliding sessions, rate limits. |
| `internal/chat` | Realtime core: sequencer, hub, WebSocket gateway, channel and message rules. |
| `internal/blob` | Blob storage (avatars, later files): a directory on the data volume by default. |
| `internal/avatar` | Avatar processing (crop, resize, PNG) and identicons. |
| `internal/rtc` | Media relay for calls: a Pion SFU forwarding each participant's tracks to the others (decision 0015); `rtctest` is a WebRTC test client. |
| `internal/signing` | HMAC signing of requests to integrations (extension commands, outgoing webhooks). |
| `internal/harness` | Fault-injection exit test: real clients, a connection-cutting proxy, lost acks, server restarts. |
| `clients/` | Every client (decision 0013); see `clients/README.md`. `clients/web` is the Vue 3 browser client; `clients/go/client` is the Go client library implementing the delivery rules. |
| `internal/webui` | Embeds and serves the built web client. |
| `internal/store` | The `Store` interface; `storetest` is the conformance suite every implementation passes. |
| `internal/store/sqlite` | Default store (decision 0004): embedded migrations, single writer, read pool. |
| `protocol/` | Protocol Buffers schema (`litecom/v1`) and the delivery rules in its README (decision 0005). |
| `gen/` | Go code generated from `protocol/`; committed, never edited by hand. |
| `tools/` | Separate Go module pinning `buf`. |
| `docs/` | Developer documentation. |
| `plans/` | Proposed designs and sequencing, one numbered file per topic. |
| `designs/` | UI, interaction and protocol designs: layouts, behaviours, mockups. |
| `decisions/` | Architecture decision records, one numbered file per decision. Accepted ones are binding. |
| `questions/` | Open questions for the owner; answered ones become decisions. |
| `memory/` | Machine-portable continuity: `project-state.md` and the dated `session-log.md`. |
| `tmp/` | Gitignored scratch (logs, output, experiments). Never committed. |

One Go module at the root (`github.com/dankennedy/litecom`), so the server and a future Go TUI share
the generated protocol package. The web client is a separate npm project in `clients/web`.

## Build, run, test

Requires Go at the version in `go.mod`, and Docker for the image.

```sh
go test ./...                                   # unit tests and the storage conformance suite
go run ./cmd/litecomd                           # :8080, data in ./data
go tool -modfile=tools/go.mod buf generate      # after changing protocol/
docker build -t litecom:dev .
(cd clients/web && npm ci && npm test && npm run build)   # web client
```

More in [docs/development.md](./docs/development.md).

## Engineering rules

- **Stack:** Go for the server (decision 0001). Use the latest stable Go and dependency versions;
  a dependency held below latest carries a comment saying why. Prefer the standard library;
  every third-party dependency must earn its place and goes in `THIRD-PARTY-NOTICES.md`.
- **No runtime internet dependency.** Anything needing the internet (`/giphy`, link previews,
  push) is an optional extension that degrades cleanly when offline.
- **Delivery guarantees are non-negotiable.** Changes to the message pipeline, sequencing, resume
  or the webhook outbox need a test that proves no loss, duplication or reordering, including
  under injected faults. `internal/harness` is that test; run it with several seeds
  (`go test ./internal/harness -args -seed=N`) when touching those paths.
- **Every event-producing change goes through the sequencer** (`chat.Service.inSequence`), and
  membership or channel changes are applied in the same store transaction as their event
  (`store.NewEvent.Change`).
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
