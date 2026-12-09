# 0006: Continuous integration

- **Status:** Accepted
- **Date:** 2026-12-09 (owner accepted the recommended default for Q-01)

## Decision

GitHub Actions runs on every pull request and every push to `main`, on Linux only:

- `go vet` and the Go tests with the race detector, including the storage conformance suite;
- `buf lint` on `protocol/`, a check that generated code is up to date, and `buf breaking`
  against `main` once `main` has a protocol;
- a Docker image build.

## Consequences

- The server targets Linux containers, so Windows and macOS runners are not needed.
- Publishing images is separate (Q-02, phase 3).
