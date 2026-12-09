# 0001: Go for the server

- **Status:** Accepted
- **Date:** 2026-12-09 (owner)

## Context

Efficiency and performance are the top priority for the backend, which ships as one Docker image
for teams under 100 people. Options considered: Go, Rust, and .NET with Native AOT.

## Decision

Write the server in Go.

## Consequences

- A single static binary and a small image (target under ~30 MB), low idle memory, and goroutines
  that suit one WebSocket per client.
- Faster to build and maintain than Rust, at some cost in peak efficiency and compile-time
  guarantees.
- Clients are not bound to Go; they use the documented protocol.
