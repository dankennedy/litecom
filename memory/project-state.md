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

- **Phase 0 built** on `feat/phase-0-skeleton`, PR #1, not merged (2026-12-09):
  - `litecom.v1` protobuf schema and delivery rules (`protocol/`), generated Go in `gen/`.
  - `store.Store`, the `storetest` conformance suite (15 tests, including concurrent appends and
    retries) and the SQLite store.
  - `litecomd` with `/healthz`, `/readyz`, `/version`; distroless image with a health check.
  - CI workflow (decision 0006); all three jobs (go, protocol, image) passed on PR #1.
- **Measured:** image 13.7 MB; idle memory 5.8 MiB; durable append about 5.5 ms on Linux in
  Docker on WSL2 (2.8 ms on Windows), fsync-bound.
- **Decided:** 0001 Go, 0002 MVP scope, 0003 public repo and MIT, 0004 SQLite default (pure-Go
  driver, benchmarked), 0005 protobuf, 0006 CI, 0007 footprint and hardware.
- **Not yet:** any messaging over the wire; there is no WebSocket endpoint or authentication.

## Branches

- `main`: docs and decisions only.
- `feat/phase-0-skeleton`: phase 0, PR #1, awaiting the owner's go-ahead to merge.

## Next

1. Owner: review and merge PR #1.
2. Phase 1 plan (002): accounts and sessions (Argon2id, invite links per Q-22's default), the
   WebSocket gateway, the send pipeline (validate, append, ack, fan-out), resume and gap fill,
   read markers, presence; and a fault-injection harness proving no loss, duplication or
   reordering across forced disconnects. Q-12 and Q-21 block phase 1 but have defaults.

## Environment notes

- Development machine: Windows 11 with Go 1.27.4 (installed with winget on 2026-12-09, in
  `C:\Program Files\Go\bin`; shells opened before the install need restarting to see it on PATH).
- Docker runs inside WSL2 on the development machine, not on the Windows host.
- `gh` on this machine has two logins; use `gh auth token --user dankennedy` for this repo.
