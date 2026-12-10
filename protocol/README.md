# litecom protocol, version 1

The `.proto` files under `litecom/v1/` are the source of truth (decision 0005). This file covers
what the schema cannot say: transport, ordering and delivery rules.

## Transport and encoding

- One WebSocket per client session at `/v1/ws`.
- The client offers a subprotocol: `litecom.v1.proto` (binary protobuf, the default) or
  `litecom.v1.json` (the canonical protobuf JSON mapping, for debugging and scripts). Each
  WebSocket message carries exactly one `ClientFrame` or `ServerFrame`.
- REST endpoints accept and return the same messages as `application/x-protobuf` or
  `application/json`; the response uses `Accept` if it names one, otherwise the request's type.
  Sign-in and invites are REST (`auth.proto` lists the endpoints); authenticated requests send
  `Authorization: Bearer <session token>`. Errors are an `Error` message with a matching HTTP
  status.
- Webhooks and HTTP slash-command extensions use Slack-compatible JSON, not this schema.

## Identity and ordering

- Users and channels have server-assigned `int64` ids.
- Every change in a channel is an `Event` with a `seq`: 1, 2, 3... per channel, with no gaps. A
  message is identified by `(channel_id, seq)`; edits, deletes and reactions point at it with
  `target_seq`.
- Every event also has a server-wide `pos`, strictly increasing across channels and never reused.

## Delivery rules

1. **Send:** the client generates a `client_msg_id` (a UUID), stores the pending message locally,
   and sends `Send`. Until it receives `SendAck` it retries with the same `client_msg_id`, including
   after reconnecting.
2. **Durable before ack, ack before fan-out:** the server acks only after the event is committed
   to storage, then pushes it to every connected member, including the sender. On the sender's
   connection the `SendAck` therefore arrives before its own `EventPush`.
3. **Idempotency:** a retry of an already stored event returns `SendAck` with `duplicate = true`
   and the original `seq`. Reusing a `client_msg_id` for a different channel is
   `ERROR_CODE_CONFLICT`.
4. **Gap fill:** a client tracks the highest `seq` per channel. A pushed event whose `seq` is more
   than one above it means events were missed; the client sends `FetchEvents` for the range.
5. **Resume:** `Hello.resume_after_pos` is the highest `pos` the client has stored. After
   `Welcome`, the server replays every event visible to the user with a higher `pos` up to
   `Welcome.head_pos`, oldest first, in `EventBatch` frames carrying the Hello's `request_id`. The
   last batch has `more = false` (it is empty when there was nothing to replay). Live events
   follow. A channel whose local `seq` is still below its `Membership.channel.last_seq` after the
   replay has an older gap, which the client fills with `FetchEvents`. A client with no local
   history sets `Hello.skip_replay`: it gets only the final empty batch and loads channels on
   demand with `FetchEvents` (`backwards = true`).
6. **Truncated resume:** if the client is more than the server's replay limit (10,000 events)
   behind, or ahead of the server, `Welcome.resume_truncated` is set and nothing is replayed. The
   client discards local history, fetches recent events per channel with `FetchEvents`
   (`backwards = true`), and continues from `head_pos`.
7. **Memberships:** `Welcome.memberships` is the complete list of the user's channels; a client
   drops any other channel it holds. During a session, `Membership` arrives before the first event
   of a newly joined channel and `MembershipRemoved` after leaving.
8. **Slow clients:** a connection that falls 1,024 frames behind is closed rather than waited for.
   The client reconnects and resumes, losing nothing.
9. **Read markers** only move forward. The server stores the highest `seq` reported by any of a
   user's clients and sends the effective `ReadMarker` to all of them.

## Requests and limits

- Every request with a non-zero `request_id` gets exactly one reply frame with that id: the
  natural result (`SendAck`, `EventBatch`, `Membership`, ...), `Ok`, or `Error`.
- Message text: 1 byte to 16 KiB of valid UTF-8. Frames: 64 KiB. Sends: 10 a second per
  connection with bursts of 20; faster sends are delayed, not rejected, so they stay in order.
- A client's sends are applied in the order it sent them on a connection. A client that retries
  must resend unacked sends in their original order and not send past one that is waiting to
  retry.
- A connection whose `Hello` has a missing, invalid or expired session is closed with WebSocket
  close code 4001; clients should stop reconnecting and sign in again. Other closes are
  transient.
- `Hello` must arrive within 10 seconds. The server pings every 30 seconds and closes connections
  that stop answering.

## Conversation rules

- **Threads** (decision 0011): a reply is `MessagePosted` with `thread_root_seq` set to a live,
  top-level message in the same channel; replies cannot have replies. Edits, deletes and
  reactions of a reply carry the reply's `thread_root_seq`, so `FetchThread` returns a whole
  thread. Clients paging history backwards from the newest event always hold a message's later
  replies, edits and reactions.
- **Edits and deletes:** authors only, plus admin deletes. A deleted message keeps its seq (a
  tombstone) and cannot be edited, replied to or reacted to.
- **Reactions:** a Unicode emoji sequence (up to 32 bytes) or a `:shortcode:`
  (`[a-z0-9_+-]{1,32}`), at most 50 different emoji per message. Adding a reaction the user
  already has, or removing one they do not, is `ERROR_CODE_INVALID`, so the log holds only real
  changes.
- **Mentions:** the server fills `Mentions` from `@username`, `@channel` (or `@everyone`) and
  `@here`; a client-supplied value is ignored. Only channel members count. `Membership` and
  `ReadMarker` carry `mention_count`: messages by others after the read marker that mention the
  user, `@channel`, or `@here` while the user was online. Mentions added by an edit are shown but
  not counted.
- **Notification levels** are stored per membership and synced to the user's devices; clients
  decide what to notify.
- `attachments`, `action` and `sender_name` on `MessagePosted` are set by the server for
  integrations and commands; clients cannot send them.

## Slash commands

- Clients send `RunCommand` with the text as typed. `ListCommands` returns the built-ins and
  extension commands for autocompletion.
- Built-ins: `/help`, `/me`, `/topic`, `/invite`, `/leave`, `/mute`, `/unmute`, and `/giphy`
  (only when the server has `LITECOM_GIPHY_API_KEY` and internet access; otherwise it answers
  with an `Ephemeral` explanation).
- Commands that post need a `client_msg_id`; a retry returns the stored ack without running the
  command again.
- **Extension commands** are registered by admins (`/v1/integrations/commands`). The server POSTs
  `application/x-www-form-urlencoded` fields `command`, `text`, `user_id`, `user_name`,
  `channel_id`, `channel_name` and `thread_root_seq`, and waits up to 3 seconds. A JSON reply
  `{"response_type": "in_channel" | "ephemeral", "text": ..., "attachments": [{"title",
  "title_link", "text", "image_url", "color"}]}` is posted or shown to the sender (ephemeral is the
  default, as in Slack). An empty reply means done; a plain-text body is shown as ephemeral.

## Passkeys

Passkey endpoints use WebAuthn's own JSON (the browser's `parse*OptionsFromJSON` and `toJSON`),
not this schema. They exist only when `LITECOM_PUBLIC_URL` names a domain (browsers refuse
passkeys for IP addresses); passwords always keep working (decision 0010).

- `POST /v1/passkeys/register/begin` (signed in) returns `{sessionId, options}`;
  `POST /v1/passkeys/register/finish` takes `{sessionId, name, credential}`.
- `POST /v1/passkeys/login/begin` returns `{sessionId, options}` for a username-less sign-in;
  `POST /v1/passkeys/login/finish` takes `{sessionId, credential}` and returns an `AuthResponse`.
- `GET /v1/passkeys` lists the user's passkeys; `DELETE /v1/passkeys/{id}` removes one.
- Each `sessionId` answers one ceremony within 5 minutes.

## Webhooks

Admins manage webhooks under `/v1/integrations/incoming` and `/v1/integrations/outgoing`. Each
webhook posts as its own bot user (`USER_ROLE_BOT`), which cannot sign in and joins the channels
it posts in.

- **Incoming:** `POST /hooks/{token}` with Slack-compatible JSON (`text`, `username` shown as the
  sender name, `attachments`), or a form field `payload` holding that JSON. Replies are plain
  text, as Slack's: `ok`, `invalid_payload` (400), `no_service` (404), `rate_limited` (429, more
  than 1 a second with bursts of 10). Send an `Idempotency-Key` header (up to 61 characters) to
  make retries safe.
- **Outgoing:** each message a person posts in the watched channel (or any public channel when
  `channel_id` is 0), optionally only when its first word is a trigger word, is POSTed as JSON:
  `delivery_id`, `webhook_id`, `channel_id`, `channel_name`, `seq`, `pos`, `thread_root_seq`,
  `user_id`, `user_name`, `text`, `trigger_word`, `timestamp_ms`. Delivery is **at least once**:
  the delivery is stored in the same transaction as the message, retried with exponential backoff
  for up to 24 hours, and survives restarts. De-duplicate on `delivery_id` (also in the
  `X-Litecom-Delivery` header). A 2xx reply `{"text": ...}` is posted by the webhook's bot, once
  per delivery however many times it is retried. Bot messages are never delivered, so integrations
  cannot loop through each other.

## Bots and delayed command responses

- **Bot accounts** (admins, `/v1/integrations/bots`) sign in with a token that does not expire and
  use the same WebSocket and REST protocol as people. Replacing or revoking a token disconnects
  anything using the old one. Bots cannot sign in with a password.
- **`response_url`:** extension commands receive a `response_url` form field. POSTing
  `{"response_type": "in_channel" | "ephemeral", "text", "attachments"}` to it posts a follow-up
  (as the user who ran the command) or shows it to them alone, up to five times within 30 minutes.
  The URLs live in server memory, so a restart ends them.

## The default channel

The server keeps one public channel (named by `LITECOM_DEFAULT_CHANNEL`, default `general`) that
every person belongs to: it is created with the first admin (or an existing channel of that name is
adopted), everyone is added at start-up and on registration, and `LeaveChannel` on it is refused.
Its `Channel.is_default` is true. Bots are not added automatically.

New accounts (registrations and bots) are announced with `UserUpdated`, so connected clients can
name them without reloading the user list.

## Retention

Admins set `SetRetention` per channel; channels without one use `LITECOM_RETENTION_DAYS` (0, the
default, keeps everything). An hourly job expires older messages **in place**: each keeps its seq,
its text, files, search entry, mentions and pin are removed, and its stored `MessagePosted` has
`expired = true` (edits of it lose their text). Clients that already hold the text keep showing it
until they reload; expired messages cannot be edited, replied to or reacted to.

## Signed requests to integrations

Every request litecom sends to an integration carries `X-Litecom-Request-Timestamp` (Unix
seconds) and `X-Litecom-Signature: v1=<hex>`, the HMAC-SHA256 of `v1:<timestamp>:<body>` keyed
with the integration's signing secret. Receivers should recompute it, compare in constant time,
and reject requests more than 5 minutes old. `internal/signing.Verify` does this in Go.

## Search

`Search` matches words (as prefixes, ignoring accents) and `"quoted phrases"` in message text and
file names, optionally narrowed with `in:#channel` and `from:@username`. Results come only from
channels the user belongs to now (Q-64), newest first, with matches marked by U+0001 and U+0002 in
the snippet. The index changes in the same transaction as each post, edit and delete.

## Markdown

Message text is Markdown source. Clients render this subset and show anything else as text:

- `*emphasis*` or `_emphasis_`, `**strong**`, `~~strikethrough~~`, `` `inline code` ``;
- fenced code blocks (```` ``` ````, optional language);
- block quotes (`>`), bulleted and numbered lists;
- links `[text](url)` and bare `http(s)://` autolinks;
- `@mentions` and `:shortcodes:`;
- a divider: a line of `---` on its own;
- a backslash before any of `` \ ` * _ ~ [ ] ( ) > # + - . ! | @ : `` makes it literal.

There is no raw HTML and no inline images; images come as attachments.

## Calls

Voice and video calls (decision 0015, plan 006). `calls.proto` holds the messages. Media flows
over WebRTC between each participant and the server, which forwards it to the others.

- **One call per channel.** A call belongs to a channel; `StartCall` in a channel with an active
  call joins it instead, so two people starting a call at once end up in the same one. Only
  members can start, join or see a call. `Welcome.calls_enabled` is false when an admin turned
  calls off, and call requests then fail with `ERROR_CODE_FORBIDDEN`.
- **History is events; live state is not.** `CallStarted` and `CallEnded` are ordinary events
  with a `seq`, replayed and fetched like messages. Who is in a call, and their mute and camera
  state, arrive as `CallState` frames: pushed to every member of the channel on each change, and
  queued after `Welcome` (and the replay) for each active call in the user's channels. Each
  `CallState` is the complete state, so the last one received wins; `ended = true` means drop it.
- **One call per user.** Joining or starting a call leaves the user's current call. A user is
  in a call on one connection at a time: `JoinCall` from another connection moves the call
  there, and the old connection gets `CallLeft` with reason `MOVED`.
- **Ringing.** A call in a direct channel rings the other members on all their connections with
  `CallRinging` (also queued after `Welcome` while it lasts), for 30 seconds. Answering on any
  device, declining, the timeout or the call ending sends `CallRingStopped` to all of them.
  Calls in channels do not ring.
- **Ending.** A call ends when its last participant leaves. In a one-to-one direct channel it
  also ends when either person leaves after both were in it, and when the callee declines. A
  call nobody answered ends as `MISSED`; that `CallEnded` mentions everyone it was still ringing,
  so it counts in their `mention_count`. A server stopping ends its calls (`SERVER_RESTART`);
  after a crash, the server ends them when it starts, with `duration_ms = 0`.
- **Dropped connections.** A participant whose connection drops stays in the call, shown with
  `reconnecting = true`, for 30 seconds. A client that reconnects within that time sends
  `JoinCall` again for its call and carries on; after it, the participant is removed. A client
  that gets `ERROR_CODE_NOT_FOUND` for that `JoinCall` treats the call as over.
- `CallLeft` tells a connection it is no longer in a call (moved, timed out, left the channel,
  the call ended, or the user left from another device); it is not sent in reply to the
  connection's own `LeaveCall`. `StartCall`, `JoinCall` and `DeclineCall` share the send rate.

### Media

- A participant that wants media sends `RtcSignal` with `connect` from the connection holding
  its place in the call (others get `ERROR_CODE_INVALID`). Clients without media, such as bots,
  never send it and cost the server nothing. `connect` again replaces the session, for example
  after a page reload or a failed connection.
- **The server makes every offer; the client only answers.** It sends a new offer whenever the
  tracks change (someone starts or stops sending), and waits for the answer to the previous one
  first, so offers never cross. The server is ICE-lite and lists all of its candidates in its
  offers; clients may trickle theirs as `candidate`, which the server accepts but does not need.
  No STUN or TURN server is involved.
- **Tracks:** the client sends its microphone on the offer's audio section. Each forwarded track
  is in a stream named `u<user id>`, with track id `mic`, so clients know whose it is. Audio is
  Opus; clients should send the `ssrc-audio-level` header extension, from which the server finds
  active speakers without decoding audio and pushes `ActiveSpeakers` to the call's participants.
- `CallParticipant.media` is true while that participant's media session is connected. If a
  session fails, the server sends `closed` and the client may `connect` again.
- A dropped WebSocket does not end a media session: after reconnecting and sending `JoinCall`,
  a client whose peer connection is still up carries on without `connect`. Moving the call to
  another connection with `JoinCall` while the old one is still open ends the old session.
- Media ports: UDP on `LITECOM_RTC_UDP_PORT` (by default the HTTP port's number) and the
  ICE-over-TCP fallback on `LITECOM_RTC_TCP_PORT` (default 8081).

## Versioning

The `v1` package only changes compatibly (new fields and messages). `buf breaking` enforces this
in CI, using wire and JSON rules because both encodings are supported. An incompatible change
needs a `v2` package and subprotocol.

## Generating code

From the repository root:

```sh
go tool -modfile=tools/go.mod buf generate
```

Go code is written to `gen/` and TypeScript to `clients/web/src/gen`; both are committed, so
building the server or the web client does not need `buf`. Run `npm ci` in `clients/web` first,
because the TypeScript plugin runs from there.
