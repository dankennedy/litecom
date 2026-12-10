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

- **Phase 0 merged** to `main` (PR #1, 2026-12-10):
  - `litecom.v1` protobuf schema and delivery rules (`protocol/`), generated Go in `gen/`.
  - `store.Store`, the `storetest` conformance suite (15 tests, including concurrent appends and
    retries) and the SQLite store.
  - `litecomd` with `/healthz`, `/readyz`, `/version`; distroless image with a health check.
  - CI workflow (decision 0006); all three jobs (go, protocol, image) passed on PR #1.
- **Measured:** image 13.7 MB; idle memory 5.8 MiB; durable append about 5.5 ms on Linux in
  Docker on WSL2 (2.8 ms on Windows), fsync-bound.
- **Decided:** 0001 Go, 0002 MVP scope, 0003 public repo and MIT, 0004 SQLite default (pure-Go
  driver, benchmarked), 0005 protobuf, 0006 CI, 0007 footprint and hardware, 0008 resume model, 0009 TLS only,
  0010 local accounts with setup URL, invites, passwords and passkeys.
- **Not yet:** any messaging over the wire; there is no WebSocket endpoint or authentication.

## Branches

- `main`: phase 0, merged from PR #1 on 2026-12-10 at the owner's request. No open branches.

## Next

1. Phase 1 per [plan 002](../plans/002-phase-1-messaging.md) (accepted 2026-12-10), in three PRs:
   1a auth and store additions, 1b gateway and sequencer, 1c Go client and fault-injection
   harness.

## Environment notes

- Development machine: Windows 11 with Go 1.27.4 (installed with winget on 2026-12-09, in
  `C:\Program Files\Go\bin`; shells opened before the install need restarting to see it on PATH).
- Docker runs inside WSL2 on the development machine, not on the Windows host.
- `gh` on this machine has two logins; use `gh auth token --user dankennedy` for this repo.
