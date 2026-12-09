# 0002: MVP feature scope

- **Status:** Accepted
- **Date:** 2026-12-09 (owner)

## Context

Plan 001 surveys Slack, Mattermost, Rocket.Chat, Zulip, Matrix/Element and Discord. litecom must
stay simple because it is meant for situations where standard comms are unavailable.

## Decision

The MVP is the rows marked **MVP** in plan 001's feature table: public and private channels, DMs
and group DMs, single-level threads, markdown, mentions, edit and delete, reactions, read markers,
avatars, presence, channel topics, per-channel notification settings, admin and member roles, the
slash-command framework, and incoming and outgoing webhooks.

File uploads, full-text search, bot accounts, pins, typing indicators and custom status follow in
v1. Voice (WebRTC) is deferred.

## Consequences

- Threads are in the MVP, so the event model carries a parent reference from the start. Whether
  they are Slack-style threads or Zulip-style topics is Q-20.
- Features outside the table need a plan before they are built.
