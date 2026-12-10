# 006: Voice and video calls

- **Status:** Accepted (2026-12-10). The owner chose the defaults for Q-70, Q-72, Q-75 and Q-77
  (decision 0015); Q-71, Q-73, Q-74 and Q-76 proceed on their defaults.
- **Scope:** voice and video calls in DMs (one-to-one, ringing) and in channels and group DMs
  (group calls that members join and leave), screen sharing, and the web client UI. Plan 001
  listed voice as "later, own plan"; this is that plan.
- **Exit criterion:** two browsers on different machines on a network with no internet access
  can hold a one-to-one video call, and eight can hold a group video call on the minimum hardware
  (decision 0007), with call history in the channel and the harness still proving delivery with
  the call events in its workload.

## 1. Constraints that shape the design

- **No runtime internet dependency.** No public STUN or TURN servers, no hosted media service.
  Everything a call needs must come from `litecomd` itself.
- **One process, one image.** No sidecar media server.
- **Small footprint.** Idle memory and the 30 MB image budget (decision 0007) still hold; calls
  cost resources only while one is running.
- **TLS only in transit** (decision 0009). Media is encrypted on the wire (DTLS-SRTP, mandatory in
  WebRTC) and decrypted at the server, as messages are. No end-to-end encryption (Q-76).
- **Browsers need a secure context** for the camera and microphone: HTTPS, or `localhost`. Over
  plain HTTP on a LAN address, calls are unavailable and the client says why.
- **Delivery guarantees apply to call events, not to media.** Call history (started, ended,
  missed) goes through the sequencer like any event. Audio and video are real-time and
  best-effort by nature: lost packets are concealed or skipped, never replayed.

## 2. Topology: an SFU built into litecomd

Recommendation (Q-70): every call, including one-to-one, goes through a **selective forwarding
unit (SFU) inside `litecomd`**, built on [Pion](https://github.com/pion/webrtc) (pure Go, MIT,
cgo-free, so the amd64/arm64 build is unaffected). Each participant holds one WebRTC connection
to the server, uploads its own tracks once, and the server forwards them to everyone else
without decoding.

Why the server, even for two people:

- **It always connects.** The server is the one address every client can already reach. Two
  clients behind different NATs or firewalls often cannot reach each other, and the usual fix
  (a TURN relay) would be the server anyway. With no internet there is no public STUN to discover
  addresses either.
- **One code path** for one-to-one and group calls, so a DM call can grow into a group call by
  adding a person without renegotiating a different topology.
- **Server-side control:** mute enforcement, participant limits, bandwidth adaptation, active
  speaker detection and call history all live in one place.

Rejected alternatives:

| Option | Why not |
|---|---|
| Peer-to-peer mesh | Each participant uploads every stream to every other; fails beyond 3 or 4 people on video, and still needs a relay for NATs |
| P2P for one-to-one, SFU for groups | Two code paths and a renegotiation when a third person joins; saves server bandwidth only for one-to-one calls. A possible later optimisation, not a starting point |
| A separate media server (LiveKit, mediasoup, Janus) | Breaks one process, one image; adds a service to deploy and secure |
| An MCU (server mixes media) | Decoding and re-encoding video needs far more CPU than the minimum hardware has |

### Networking

- The server is **ICE-lite** with known candidates; clients need no STUN.
- **Media on one UDP port** for all calls (Pion's UDP mux), by default the same number as the HTTP
  port: `8080/tcp` for HTTP and `8080/udp` for media (Q-74). Set with `LITECOM_RTC_UDP_PORT`.
- **ICE over TCP fallback** on `LITECOM_RTC_TCP_PORT` (default `8081`) for networks that block UDP.
  Worse under loss, but it connects.
- **Advertised address:** the server offers its interface addresses by default; behind NAT or in
  Docker the admin sets `LITECOM_RTC_PUBLIC_IPS` (comma-separated) to what clients should dial.
  The healthcheck and startup log say which addresses are advertised.
- **TURN over TLS on 443** (for networks that allow only HTTPS) is deferred; it needs either a
  second public port or multiplexing with HTTPS, and teams under 100 on their own network rarely
  need it.

## 3. Calls in the model

- A call belongs to a **channel**. A DM call is a call in the DM channel; a group call (Slack's
  huddle) is a call in a channel or group DM. At most **one active call per channel**; starting
  one while another is active joins it instead, so two people pressing "call" at once end up in
  the same call.
- Only channel members can start, join or be offered a call's media. Leaving the channel leaves
  its call.
- **Ringing** (Q-72): a call in a one-to-one DM rings the other person on all their connected
  clients until they accept, decline, or 30 seconds pass. A call in a group DM rings every member.
  A call in a channel does not ring: members see "call in progress" in the channel and sidebar
  and get a notification following their channel notify level.
- A user is in **at most one call at a time**. Ringing a user who is already in a call shows them
  the incoming call alongside their current one; accepting leaves the old call.
- **Limits** (Q-71): 25 participants per call (`LITECOM_CALL_MAX_PARTICIPANTS`), with video from
  at most 25 senders but each receiver subscribing to the ones on screen.
- Admins can turn calls off server-wide with `LITECOM_CALLS=off`; the capability is reported in
  `Welcome` so clients hide the buttons.

### History: call events

Two new event kinds, written through `chat.Service.inSequence` like every other event, so they
take a `seq`, replay on resume and appear in history (Q-75):

- `CallStarted {call_id, kind: audio | video}`: authored by the user who started it.
- `CallEnded {call_id, started_seq, duration_ms, participant_ids, reason}`, with `reason` one of
  `ended`, `missed` (a DM call nobody answered), `declined`, or `server_restart`.

Clients render these as "Alice started a call" (with a Join button while it is active) and
"Call ended, 12 minutes" or "Missed call from Alice". A missed call counts towards the callee's
`mention_count`, so it shows as unread like a mention.

**Restart:** media state lives only in memory, so a restart ends every call. On startup the server
writes `CallEnded {reason: server_restart}` for every `CallStarted` without an end, through the
sequencer, before accepting connections. Clients then offer "Rejoin".

### Live state: not stored

Who is in a call, who is muted, who has video on and who is speaking change many times a second
and are worthless after the call. They follow the typing and presence pattern: pushed frames,
never stored, rebuilt from the server's memory. `Welcome` carries the active calls in the user's
channels, so a reconnecting client has the full picture.

## 4. Protocol

Signalling travels over the existing WebSocket; there is no second signalling channel. New frames
(client-visible, so `protocol/` changes in the same PR, decision 0005):

| Frame | Direction | Purpose |
|---|---|---|
| `StartCall {channel_id, video}` | client | Start a call, or join the active one; reply `CallState` |
| `JoinCall {call_id}` | client | Join, including accepting a ring; reply `CallState` |
| `LeaveCall {call_id}` | client | Leave; the call ends when the last person leaves |
| `DeclineCall {call_id}` | client | Stop ringing on all the user's clients |
| `SetCallMedia {call_id, audio, video, screen}` | client | Mute and camera state, so others' UIs are right before media arrives |
| `RtcSignal {call_id, sdp \| ice_candidate}` | both | Offer, answer and trickle ICE between a client and the SFU |
| `CallState {call, participants[]}` | server | Full state of one call; pushed to channel members on every change |
| `CallRinging {call, caller_id}` | server | Ring; `CallRingStopped {call_id, reason}` ends it |
| `ActiveSpeakers {call_id, user_ids[]}` | server | Throttled to 4 a second |

Rules to spell out in `protocol/README.md`:

- **Negotiation:** the client makes the first offer with its send tracks; after that the SFU
  sends offers whenever forwarded tracks are added or removed. Perfect-negotiation style, with
  the server as the "polite" side resolving glare.
- **Track identity:** each track's `msid` names the user and the source (`mic`, `camera`,
  `screen`) so clients can label tiles without extra frames.
- **WebSocket drop during a call does not end it.** Media keeps flowing over its own connection.
  The participant stays in the call for a 30-second grace period; when the WebSocket comes back
  with `Hello`, the client re-sends `JoinCall` for its call and gets the current `CallState`.
  If the media path fails (network change), the client performs an ICE restart over signalling.
- **Requests** follow the existing `request_id` rules; signalling frames count towards the frame
  rate limit but have their own allowance so a renegotiation burst is not delayed behind messages.

## 5. Media

- **Audio:** Opus with in-band FEC and DTX (silence costs almost nothing). Every participant's
  audio is forwarded to everyone, since a team call rarely has more than a few speakers at once.
  Active speaker detection reads the RTP audio-level header extension (RFC 6464); no decoding.
- **Video:** VP8 by default (every browser, simulcast works everywhere); H.264 accepted when a
  client offers only that. Senders publish **simulcast** in three layers (about 180p, 360p, 720p).
  The SFU picks a layer per receiver from congestion feedback (transport-wide congestion control)
  and the tile size the receiver reports, so a weak connection gets the low layer without
  affecting anyone else. Keyframe requests (PLI) are forwarded on layer switches and joins.
- **Screen share:** a second video track with source `screen`, sent as a single high-resolution,
  low-frame-rate layer; one sharer at a time per call.
- **Loss handling:** NACK and retransmission for video, FEC for audio, both standard in Pion's
  interceptors.

## 6. Footprint and measurement

The SFU starts lazily: the UDP listener opens at startup but no WebRTC state exists until the
first call, so **idle memory should not move**. To measure in 6b and 6d, and record in the PRs:

- image and binary size with Pion linked (budget: stay under 30 MB);
- idle memory with calls enabled;
- memory and CPU per participant, and total for an 8-person video call and a 25-person audio call
  on 1 vCPU and 512 MB;
- server egress for those calls (forwarding is bandwidth-bound: an 8-person call with every
  receiver on the middle layer is roughly 8 × 7 × 0.5 Mbit/s, about 28 Mbit/s, which is what the
  host's network must carry).

A Go benchmark of the forwarding loop (packets in, packets out to N subscribers) guards the hot
path, as fan-out has one.

## 7. Web client

- **Entry points:** a call button (with voice or video) in the toolbar of DMs and channels; Join on
  the `CallStarted` row and on the "call in progress" banner; a speaker icon on sidebar entries with
  an active call.
- **Incoming call:** a toast with Accept (voice or video) and Decline, a ring sound bundled in the
  image (no internet), and a browser notification when the tab is in the background (Q-44 already
  covers permission).
- **In a call:** a panel with a grid view (up to 9 tiles, then paged) and a speaker view, the active
  speaker highlighted; controls for mute, camera, screen share, device selection (microphone,
  camera, speaker output) and leave. Navigating to other channels collapses it to a bar that stays
  visible.
- **Before joining:** a device check with camera preview and microphone level, remembered per
  device.
- **Unavailable cases** explained in place: no secure context, permission denied, no devices,
  calls turned off.
- **Bundle:** call code loads as its own chunk on first use, so the 250 KiB budget (decision 0014)
  is unaffected for people who never call.
- **Headers:** `Permissions-Policy: camera=(self), microphone=(self), display-capture=(self)`
  alongside the existing CSP.

## 8. Other clients

The protocol is plain WebRTC with standard SDP, so the parked clients can join later: a Capacitor
app uses the platform web view's WebRTC; an Avalonia desktop app would need a WebRTC library
(choice deferred to its own plan); the TUI can show call state and could join audio-only through
Pion. The Go client library gains the signalling frames in 6a so bots and tests can drive calls.

## 9. Testing

- **Signalling and lifecycle (6a):** real server, real WebSockets: ring, accept, decline, timeout
  to missed, busy, two people starting at once ending in one call, leaving the channel, the last
  person leaving, WebSocket drop within and beyond the grace period, restart writing
  `server_restart` ends.
- **Media (6b onwards):** Go integration tests with Pion clients on both ends publishing synthetic
  Opus and VP8 (with simulcast) tracks, asserting that every subscriber receives every expected
  track, that layer switching follows constrained bandwidth, and that packets survive injected
  loss within the concealment budget. A UDP fault proxy alongside the harness's TCP one.
- **Harness:** call events join the workload; the seeds still prove exactly-once delivery of
  events across restarts, including the restart cleanup.
- **Browser:** Chrome with `--use-fake-device-for-media-stream` for automated checks of the web
  client, then a manual call between two real machines on a LAN with the internet unplugged.

## 10. Sequence

Each PR merges on its own with CI green; calls stay hidden in the web client until 6c.
Progress: 6a merged in PR #23 (2026-12-10). 6b on `feat/calls-sfu-audio`.

**6b deviations and findings (2026-12-10):**

- Signalling is simpler than §4: the server makes every offer and the client only answers, so
  there is no glare to resolve; and a client asks for media with `RtcSignal{connect}`, so
  clients without media (bots, the Go library) never cost a peer connection. ICE restart on a
  network change becomes "connect again" until 6e.
- When `LITECOM_RTC_PUBLIC_IPS` is set, only the address families it covers are offered (the
  media sockets are bound to those families), so an IPv4-only setting no longer leaks the
  host's IPv6 interface addresses.
- The public-address rewrite and ICE over TCP were tested only on loopback; a container behind
  Docker's NAT is untested.
- Measured: binary 17.9 to 23.0 MB, image 17.6 to 25.2 MB, idle memory 6.9 to 8.4 MiB (all
  within decision 0007). `BenchmarkAudioFanOut24`: 230 µs per packet delivered to 24 listeners
  with the clients in the same process (an upper bound on the relay's share), about 100,000
  packet deliveries a second on the development machine; per-participant cost on 1 vCPU is
  measured with video in 6d.

| PR | Content |
|---|---|
| 6a | Protocol frames and events, call lifecycle and ringing in `internal/chat`, restart cleanup, Go client library support, `LITECOM_CALLS`. No media yet |
| 6b | `internal/rtc`: Pion SFU, UDP mux, ICE-TCP, advertised addresses, audio forwarding and active speaker; Docker `EXPOSE 8080/udp 8081`; deployment docs (ports, firewall, NAT); first measurements |
| 6c | Web: voice calls end to end (ring, accept, group join, mute, devices, collapsed bar) |
| 6d | Video with simulcast and per-receiver layer selection; web grid and speaker views, camera preview; measurements for the 8-person call |
| 6e | Screen sharing; ICE restart on network change; UDP fault tests; manual LAN check without internet |

New dependency: `github.com/pion/webrtc/v4` and its Pion modules, added to
`THIRD-PARTY-NOTICES.md` in 6b. It earns its place: WebRTC (ICE, DTLS, SRTP, RTCP, congestion
control) is not something to write from the standard library.

## 11. Out of scope

Recording and transcription, dial-in from phones, end-to-end encryption (insertable streams could
add it later without changing topology), background blur and noise suppression beyond what
browsers do, TURN over TLS on 443, and calls between servers.

## 12. Questions

New, Q-70 to Q-77 in [questions/README.md](../questions/README.md); defaults as above.
