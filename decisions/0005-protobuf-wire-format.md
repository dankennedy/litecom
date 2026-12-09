# 0005: Protocol Buffers on the wire

- **Status:** Accepted
- **Date:** 2026-12-09 (owner asked for an efficient format such as MessagePack or protobuf;
  protobuf chosen on their behalf)

## Context

The wire format must be efficient, and several independently written clients (browser, desktop,
terminal, bots) must speak it correctly as the protocol evolves.

## Decision

Use Protocol Buffers (proto3) for the client protocol over WebSocket and REST. The `.proto` files in
`protocol/` are the source of truth. Binary is the default encoding; the canonical protobuf JSON
mapping of the same schema is offered for debugging and scripts. Webhooks and HTTP slash-command
extensions stay Slack-compatible JSON.

MessagePack was the alternative: similarly compact, but schemaless, so compatibility between
clients would rest on documentation alone.

## Consequences

- One schema generates types for Go, TypeScript (`protobuf-es`) and other client languages.
- Field numbers give forward and backward compatibility; `buf breaking` in CI catches
  incompatible changes.
- Frames are not human-readable on the wire; the JSON mode and a small decoding tool cover
  debugging.
- Go uses `google.golang.org/protobuf`; a faster marshaller (for example `vtprotobuf`) only if a
  benchmark justifies it.
