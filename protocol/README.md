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
2. **Durable before ack:** the server acks only after the event is committed to storage, then
   pushes it to every connected member, including the sender's other clients.
3. **Idempotency:** a retry of an already stored event returns `SendAck` with `duplicate = true`
   and the original `seq`. Reusing a `client_msg_id` for a different channel is
   `ERROR_CODE_CONFLICT`.
4. **Gap fill:** a client tracks the highest `seq` per channel. A pushed event whose `seq` is more
   than one above it means events were missed; the client sends `FetchEvents` for the range.
5. **Resume:** `Hello.resume_after_pos` is the highest `pos` the client has stored. After
   `Welcome`, the server replays every event visible to the user with a higher `pos` (in
   `EventBatch` frames, oldest first) up to `Welcome.head_pos`, then pushes live events.
6. **Read markers** only move forward. The server stores the highest `seq` reported by any of a
   user's clients and sends the effective `ReadMarker` to all of them.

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
