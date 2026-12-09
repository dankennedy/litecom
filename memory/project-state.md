# Project state

Machine-portable state of play for humans and agents. Update whenever it changes; use absolute
dates.

**Last updated:** 2026-12-09

## ▶ Start here

1. Run `/catch-up`, or read `AGENTS.md`, then this file, then the newest entry of
   [session-log.md](./session-log.md).
2. Check [questions/README.md](../questions/README.md) for anything marked *now* or *phase 0*.
3. Commit with the personal identity in the repo's local git config (decision 0003). Remote:
   public `dankennedy/litecom`.

## Where things are

- **Design phase.** No code yet.
- [Plan 001](../plans/001-architecture-and-roadmap.md) holds the feature survey, architecture,
  delivery guarantees, storage abstraction, extensions, security, deployment and roadmap.
- **Decided:** Go server (0001), MVP scope (0002), public repo with MIT licence (0003), SQLite
  default store (0004), Protocol Buffers on the wire (0005).
- **Open before phase 0:** Q-01, Q-13, Q-14 (all have defaults).

## Next

1. Owner: review plan 001 and the phase 0 questions, or accept the defaults.
2. Phase 0: `.proto` schema and protocol notes in `protocol/`, Go module skeleton in `server/`, `Store` interface with
   its conformance suite, SQLite store, Dockerfile, CI.

## Environment notes

- Development machine: Windows 11 with Go 1.27.4 (installed with winget on 2026-12-09, in
  `C:\Program Files\Go\bin`; shells opened before the install need restarting to see it on PATH).
- Docker runs inside WSL2 on the development machine, not on the Windows host.
- `gh` on this machine has two logins; use `gh auth token --user dankennedy` for this repo.
