# Open questions

Questions for the owner. **Blocks** says when an answer is needed: *now* (before the next step),
or the phase it gates (phases in plan 001). Each has a recommended default; work proceeds on the
default when a question is not blocking and says so. Answered questions move to the Answered
section with the date, and any resulting decision goes in `decisions/`.

## Repository and workflow

| # | Question | Blocks | Recommended default |
|---|---|---|---|
| Q-02 | Publish the image to GitHub Container Registry on a `v*` tag? | phase 3 | Yes, `ghcr.io/dankennedy/litecom`, amd64 and arm64 |

## Architecture

| # | Question | Blocks | Recommended default |
|---|---|---|---|

## Features

| # | Question | Blocks | Recommended default |
|---|---|---|---|
| Q-60 | Largest upload? | 5b | 25 MB, set with `LITECOM_MAX_UPLOAD_MB` |
| Q-62 | Who may pin messages? | 5d | Any channel member, as in Slack |
| Q-63 | Who may create bot accounts? | 5e | Admins |
| Q-64 | Search: only channels the user belongs to now (not ones they have left)? | 5c | Yes |
| Q-65 | Per-user file storage quota? | 5b | None; the 25 MB per-file limit only |
| Q-61 | Message history retention: keep forever by default, with optional per-channel limits? (was Q-23) | 5f | Keep forever |
| Q-28 | Passkeys: also allow them as the only credential (no password) for an account? | phase 3 | No; every account keeps a password, since passkeys fail without a trusted certificate and domain |
| Q-30 | Who may create integrations (incoming and outgoing webhooks, extension slash commands)? | phase 2 | Admins only |
| Q-31 | Avatars: served only to signed-in users? | phase 2 | Yes; the web client fetches them with its session |
| Q-32 | Outgoing webhooks: how long to keep retrying an unreachable receiver? | phase 2 | 24 hours with backoff, then give up and log |
| Q-42 | TUI language: Go, sharing the Go client library? | TUI | Go with Bubble Tea |
| Q-43 | Web client language: English only for now, with strings kept in one place so translations can be added? | phase 3 | Yes |
| Q-44 | Browser notifications (the Notification API) while the tab is open, following each channel's notify level? | phase 3 | Yes, after the user grants permission |
| Q-24 | Guest (single-channel) accounts needed? | phase 4 | Not in v1 |

## Calls (plan 006)

| # | Question | Blocks | Recommended default |
|---|---|---|---|
| Q-70 | Route every call, one-to-one included, through an SFU inside `litecomd` (rather than peer to peer)? | 6a | Yes; it always connects with no internet or STUN, and one code path serves both call types |
| Q-71 | Largest call? | 6b | 25 participants (`LITECOM_CALL_MAX_PARTICIPANTS`); receivers subscribe only to the video on screen |
| Q-72 | Which calls ring? | 6a | One-to-one and group DMs ring for 30 seconds; channel calls do not ring, they show as in progress and notify by notify level |
| Q-73 | Screen sharing in this plan? | 6e | Yes, one sharer at a time per call |
| Q-74 | Media ports? | 6b | UDP on the HTTP port number (8080/udp), ICE over TCP on 8081 as a fallback |
| Q-75 | Record calls in channel history (started, ended, missed) as events? | 6a | Yes; a missed call counts as a mention |
| Q-76 | End-to-end encrypted calls? | 6b | No, consistent with decision 0009; media is encrypted in transit and the server forwards it |
| Q-77 | Who may start a call in a channel? | 6a | Any member, as with posting |

## Clients

| # | Question | Blocks | Recommended default |
|---|---|---|---|

## Answered

| # | Answer (owner, 2026-12-09) | Recorded in |
|---|---|---|
| Q-90 | Backend language: Go | decision 0001 |
| Q-91 | MVP scope: the proposed core | decision 0002 |
| Q-92 | Public repository under `dankennedy`, MIT licence as in the owner's other projects | decision 0003 |
| Q-10 | SQLite is the default store; storage stays pluggable | decision 0004 |
| Q-11 | Efficient binary wire format: Protocol Buffers (owner suggested MessagePack or protobuf) | decision 0005 |
| Q-01 | CI on GitHub Actions for each PR, Linux only (default) | decision 0006 |
| Q-13 | Footprint targets as written in plan 001 (default) | decision 0007 |
| Q-14 | 1 vCPU, 512 MB RAM, amd64 and arm64 (default) | decision 0007 |
| Q-12 | Per-channel seq for ordering plus a server-wide pos cursor for resume (2026-12-10) | decision 0008 |
| Q-21 | TLS only; at-rest encryption left to the host (2026-12-10) | decision 0009 |
| Q-22 | Seed an admin readable from the server's logs; invite links sent to email addresses; recipients set a password or passkey; SSO later; no central accounts (2026-12-10) | decision 0010 |
| Q-25 | One-time setup URL in the logs (2026-12-10) | decision 0010 |
| Q-26 | 30-day sliding sessions (2026-12-10) | decision 0010 |
| Q-27 | 16 KiB message text limit (2026-12-10) | plan 002 §2 |
| Q-20 | Slack-style single-level threads (2026-12-10) | decision 0011 |
| Q-40 | Vue 3 (2026-12-10) | decision 0012 |
| Q-41 | Desktop is a native Avalonia client, not a Tauri wrapper; clients grouped under clients/ (2026-12-10) | decision 0013 |
