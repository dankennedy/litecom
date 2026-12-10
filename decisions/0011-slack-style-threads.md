# 0011: Slack-style threads

- **Status:** Accepted
- **Date:** 2026-12-10 (owner, Q-20)

## Decision

Threads are single-level replies to a top-level message, as in Slack. A reply is a
`MessagePosted` with `thread_root_seq` set to the root's seq in the same channel. Replies to
replies are not allowed, and there are no Zulip-style topics.

## Consequences

- Threads live in the channel's event log, so ordering, resume and gap fill cover them unchanged.
- Events that act on a reply (edits, deletes, reactions) carry the reply's `thread_root_seq`, so a
  whole thread can be fetched by one query.
- "Also send to channel" and thread follow/unread tracking are v1, not phase 2.
