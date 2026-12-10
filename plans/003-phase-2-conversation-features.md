# 003: Phase 2, conversation features and integrations

- **Status:** Accepted (2026-12-10): the owner chose Slack-style threads (decision 0011) and asked
  to continue; open points proceed on the defaults in Q-30 to Q-32. **Implemented** 2026-12-10 in
  PRs #5 (2a), #6 (2b), #7 (2c) and #8 (2d); see §11.
- **Scope:** the remaining MVP rows of plan 001: threads, reactions, mentions and per-channel
  notification settings, markdown rules, profiles and avatars, slash commands (with `/giphy`), and
  incoming and outgoing webhooks. The web client is phase 3.
- **Exit criterion:** the MVP feature table is complete at the protocol level, every feature is
  covered by end-to-end tests, and the harness still proves exactly-once, in-order delivery with
  threads and reactions in the workload and webhooks receiving under faults.

## 1. Threads (decision 0011)

- A reply is `MessagePosted` with `thread_root_seq` = the root's seq. The root must be a live,
  top-level message in the same channel.
- The server sets `thread_root_seq` on edits, deletes and reactions of a reply to the reply's root,
  so `FetchThread(channel_id, root_seq)` is one indexed query: the root, its replies, and every
  event targeting either.
- Clients page channel history backwards from the newest event, so a loaded message always has its
  later replies, edits and reactions loaded too; no server-side summaries are needed. `FetchThread`
  serves opening a thread whose root is not loaded (for example from a mention).

## 2. Reactions

- `ReactionAdded` and `ReactionRemoved` target a live message. Emoji are a Unicode emoji sequence
  (up to 32 bytes) or a `:shortcode:` (`[a-z0-9_+-]{1,32}`); clients map shortcodes to images.
- The store keeps current reactions in a `reactions` table, changed in the same transaction as the
  event (`store.NewEvent.Change` gains reaction add and remove). Adding a reaction the user already
  has, or removing one they do not, is rejected as a no-op (`ERROR_CODE_INVALID`), so the log only
  holds real changes. At most 50 distinct emoji per message.

## 3. Mentions and notification settings

- The server parses `@username`, `@channel` and `@here` in posted and edited text and fills
  `MessagePosted.mentions` (user ids, channel, here). Clients never set it. Only channel members
  count; `@here` resolves to members online at send time.
- A `mentions` table (user id, channel id, seq; user id 0 for `@channel`) lets `Membership` carry
  `mention_count`: mentions after the user's read marker, so badges are right without loading
  history.
- Each membership has a `notify_level`: all messages, mentions only, or muted. `SetNotifyLevel`
  changes it and pushes the updated `Membership` to the user's other connections. The server
  decides nothing about notifications itself; clients do, from these fields.

## 4. Markdown

The server stores source text. `protocol/README.md` defines the subset clients render: emphasis,
strong, strikethrough, inline code, fenced code blocks, block quotes, lists, links and autolinks,
`@mentions` and `:shortcodes:`. No raw HTML and no inline images; images come as attachments (§6).

## 5. Profiles and avatars

- `UpdateProfile` (display name) and avatar changes push `UserUpdated` to every connection.
- `POST /v1/users/me/avatar` takes PNG, JPEG, GIF or WebP up to 5 MB. The server decodes it,
  centre-crops it square, resizes to 256 and 64 pixels, stores PNGs through a `BlobStore` (the
  data volume by default) and bumps `avatar_version`.
- `GET /v1/avatars/{user_id}/{size}` serves the image with immutable caching when `?v=` matches,
  and a generated identicon for users without one. Signed-in users only (Q-31); browsers fetch
  with the session and use blob URLs.
- `golang.org/x/image` adds WebP decoding and high-quality scaling.

## 6. Slash commands

- `RunCommand {channel_id, thread_root_seq, client_msg_id, text}`. The reply is a `SendAck` when a
  message was posted, `Ok` for an action, an `Ephemeral` frame (shown only to the sender, never
  stored), or an `Error`. A retry with the same `client_msg_id` returns the stored result without
  running the command again.
- Built-ins: `/help`, `/me` (posts an action message), `/topic`, `/invite @user`, `/leave`,
  `/mute` and `/unmute`.
- **`/giphy query`** is an optional built-in, enabled by `LITECOM_GIPHY_API_KEY`. It searches Giphy
  (rating G) and posts a message with an image attachment. Without the key or the internet it
  answers with an ephemeral explanation.
- **Extension commands** (admins register name, URL and secret): the server POSTs a Slack-style
  form (`command`, `text`, `user_id`, `user_name`, `channel_id`, `channel_name`) signed with
  HMAC-SHA256 over timestamp and body (`X-Litecom-Signature`, `X-Litecom-Request-Timestamp`), with
  a 3-second timeout. A JSON reply `{response_type: in_channel|ephemeral, text, attachments}`
  becomes a posted message or an ephemeral one. Delayed responses (`response_url`) are v1.
- `MessagePosted` gains `action` (for `/me`) and `attachments` (title, title link, text, image URL,
  colour), used by `/giphy`, extension commands and webhooks.

## 7. Webhooks

- **Bot users:** each integration posts as a bot user (`USER_ROLE_BOT`, no password, cannot sign
  in). Messages may carry a per-message display name override, as Slack's `username`.
- **Incoming:** `POST /hooks/{token}` with Slack-compatible JSON (`text`, `username`, `icon_url`
  ignored, `attachments`). An `Idempotency-Key` header becomes the `client_msg_id`, so senders can
  retry safely. Paced at 1 message a second, bursts of 10, per hook.
- **Outgoing:** a hook watches one channel (or all public channels), optionally only messages
  starting with trigger words. When the sequencer appends a matching message from a non-bot user,
  it writes an outbox row **in the same transaction** (`store.NewEvent.Outbox`). A dispatcher
  delivers rows with signed JSON POSTs (10 s timeout), retrying with exponential backoff for up to
  24 hours (Q-32). Delivery is at least once; `X-Litecom-Delivery` carries a stable id for the
  receiver to de-duplicate. A JSON `{text}` reply is posted back by the hook's bot, idempotently.
- **Management:** admins (Q-30) create, list and delete integrations under `/v1/integrations/`.
  Secrets and hook URLs are shown once at creation.

## 8. Store additions (all in the conformance suite)

Thread query and index on `(channel_id, thread_root_seq)`; reactions table and change; mentions
table and counts; member `notify_level`; user display name and avatar version updates; blobs;
bot users; integrations; the outbox (enqueue with an event, claim due rows, complete, reschedule).

## 9. Delivery order (four PRs)

| PR | Content |
|---|---|
| 2a | Threads, reactions, mentions, notification settings, attachments and `action` in the protocol; harness workload gains replies and reactions |
| 2b | Profiles, avatars and identicons, `BlobStore` |
| 2c | Slash commands: framework, built-ins, `/giphy`, extension commands |
| 2d | Bot users, incoming and outgoing webhooks, outbox dispatcher; harness adds an outgoing-webhook receiver under faults |

## 10. Deferred to v1

"Also send to channel" for thread replies, thread follow and unread tracking, delayed command
responses (`response_url`), bot accounts with their own API tokens, file uploads, search, pins.

## 11. Outcome (2026-12-10)

- All four PRs merged; the MVP feature table is complete at the protocol level.
- The harness workload now includes thread replies, reaction toggles and an outgoing webhook on
  every public channel whose receiver fails 20% of attempts during faults. It verifies exactly-once
  delivery to clients, at-least-once delivery to the webhook (no deliveries for direct or bot
  messages), and exactly one bot reply per delivery that asked for one. 30/30 seeds pass.
- Bugs found and fixed on the way:
  - CI caught a client stuck behind the server on a slow runner. Four stall paths were fixed: failed
    gap fills were not retried; a truncated resume never refilled; any policy close stopped the
    client for good (bad sessions now close with code 4001); the harness misjudged empty channels.
  - Duplicate reactions reported "that name is taken"; they are now `ERROR_CODE_INVALID`.
  - The blob store accepted `..` key segments; keys must now start each segment with a letter or
    digit.
- Deviation: outgoing webhook replies post in the triggering message's thread when it was a reply,
  and in the channel otherwise.
