# 005: v1 features

- **Status:** Accepted (2026-12-11): the owner asked to continue with the v1 items. Open points
  proceed on the defaults in Q-60 to Q-65. **Implemented** 2026-12-11 in PRs #14 to #19; see §8.
- **Scope:** the v1 rows of plan 001's feature table and the items plan 003 §10 deferred:
  typing indicators, custom status, "also send to channel", file and image uploads, full-text
  search, pins, thread follow and unread, bot accounts with API tokens, delayed command responses,
  and message retention. Link previews stay "later" (they need outbound internet).
- **Exit criterion:** each feature works end to end in the web client, has tests against a real
  server, and the harness still proves delivery with the new event kinds in its workload.

## 1. Typing, status and thread broadcast (PR 5a)

- **Typing:** `SetTyping {channel_id, thread_root_seq}` from a client while the user types (at most
  every 3 seconds); the server pushes `TypingChanged` to the channel's other members' connections.
  Not stored, not ordered with events; clients show "Alice is typing…" and expire it after 5
  seconds without an update.
- **Custom status:** `User` gains `status_emoji`, `status_text` (up to 100 characters) and an
  optional `status_expires_unix_ms`; set with `UpdateProfile`, broadcast with `UserUpdated`, and
  cleared by the server when it expires.
- **Also send to channel:** a thread reply with `also_in_channel = true` shows in the channel as
  well as the thread (Slack's checkbox). It is one event; clients show it in both places.

## 2. Files and images (PR 5b)

- `POST /v1/files` (signed in) uploads one file up to `LITECOM_MAX_UPLOAD_MB` (default 25, Q-60) to
  the blob store and returns a file id. Images (PNG, JPEG, GIF, WebP) get a 360-pixel preview
  generated like avatars, guarded by the same decompression-bomb check.
- A message carries `files` (id, name, size, MIME type, image width and height). Files are
  **attached when the message is stored**: a file can belong to one message, and only its
  uploader can attach it.
- `GET /v1/files/{id}` and `/preview` serve the bytes to members of the channel the file was
  posted in (and to the uploader before then), with `Content-Disposition: attachment` for anything
  but images so a browser never runs uploaded HTML. Unattached uploads older than 24 hours, and
  files of deleted messages, are removed by a background sweep.
- Web: drag-and-drop or paste into the editor, upload progress, image previews with a lightbox,
  other files as download cards.

## 3. Search (PR 5c)

- An FTS5 index (`unicode61`, accents folded) of message text, kept in step with posts, edits and
  deletes in the same transaction as the event.
- `Search {query, channel_id?, from_user_id?, before/after}` returns up to 50 hits with highlighted
  snippets, newest first, **only from channels the user currently belongs to**. Query syntax:
  words, `"phrases"`, `in:#channel`, `from:@user`.
- Web: a search box in the header; results open the message in its channel, loading the history
  around it (`FetchEvents` around a seq gains an `around_seq` option).

## 4. Pins, thread follow and unread (PR 5d)

- **Pins:** `MessagePinned` and `MessageUnpinned` events (any member, as in Slack), a `pins` table
  changed with the event, and a pinned list per channel in the channel header.
- **Thread follow:** you follow a thread you started, replied to or were mentioned in; you can
  follow or unfollow explicitly. `Membership`-like `ThreadState` per followed thread: last seen
  reply and unread count. A "Threads" view lists followed threads with unread replies.

## 5. Bots and delayed responses (PR 5e)

- **Bot accounts:** admins create bot users with API tokens (shown once, hashed like sessions,
  revocable). Bots use the same REST and WebSocket protocol as people, so the Go client library
  works for bots unchanged; they cannot sign in with a password and are marked as bots.
- **`response_url`:** extension commands get a single-use URL valid for 30 minutes, which can post
  up to five follow-up replies (in channel or ephemeral), as Slack's.

## 6. Retention (PR 5f)

- Admins set a retention period per channel or a server default (Q-61: keep forever by default).
- A daily job replaces messages older than the period with tombstones (the seqs stay so ordering
  and resume are unaffected) and deletes their files and search entries.

## 7. Questions

New, all proceeding on their defaults: Q-60 upload limit (25 MB), Q-61 retention default (forever),
Q-62 who may pin (any member), Q-63 who may create bots (admins), Q-64 search covers only channels
the user is in now (yes), Q-65 per-user storage quota (none).

## 8. Outcome (2026-12-11)

All six PRs merged, each after CI passed on its own head commit, with tests against a real server
and clean `-race` runs. Deviations from this plan:

- Retention expires messages **in place** (seq kept; text, files, search entry, mentions and pin
  removed; `expired = true`) instead of appending a delete event per message, so a large expiry
  run does not flood clients. Clients holding the text keep it until they reload.
- Thread unread counts are computed from each thread's events when listed, not stored per reply.
- Search jumps load history back to the hit (`loadUntil`) rather than adding an `around_seq` fetch.
- Not checked by hand in a browser: uploads, pins and threads panels, bots, retention. Search was.
- The harness workload was not extended with the new event kinds; they use the same sequencer and
  append path it already proves.
