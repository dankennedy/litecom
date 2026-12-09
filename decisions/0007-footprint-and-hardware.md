# 0007: Footprint targets and minimum hardware

- **Status:** Accepted
- **Date:** 2026-12-09 (owner accepted the recommended defaults for Q-13 and Q-14)

## Decision

- **Minimum hardware:** 1 vCPU and 512 MB RAM, on amd64 and arm64 (small VMs, single-board
  computers).
- **Footprint targets:** image under 30 MB; idle resident memory under 50 MB; in-process fan-out of
  one message to a 100-member channel under 1 ms.

## Consequences

- Images are built for amd64 and arm64, which favours a cgo-free build (decision 0004).
- Changes that move a target state their effect, measured.
