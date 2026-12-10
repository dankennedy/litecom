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
   replay has an older gap, which the client fills with `FetchEvents`.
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
- `Hello` must arrive within 10 seconds. The server pings every 30 seconds and closes connections
  that stop answering.
- Threads and reactions are rejected with `ERROR_CODE_INVALID` until phase 2.

## Versioning

The `v1` package only changes compatibly (new fields and messages). `buf breaking` enforces this
in CI, using wire and JSON rules because both encodings are supported. An incompatible change
needs a `v2` package and subprotocol.

## Generating code

From the repository root:

```sh
go tool -modfile=tools/go.mod buf generate
```

Go code is written to `gen/` and committed, so building the server does not need `buf`.
