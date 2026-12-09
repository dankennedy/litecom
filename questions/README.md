# Open questions

Questions for the owner. **Blocks** says when an answer is needed: *now* (before the next step),
or the phase it gates (phases in plan 001). Each has a recommended default; work proceeds on the
default when a question is not blocking and says so. Answered questions move to the Answered
section with the date, and any resulting decision goes in `decisions/`.

## Repository and workflow

| # | Question | Blocks | Recommended default |
|---|---|---|---|
| Q-01 | CI: GitHub Actions running tests, the conformance suite and an image build on each PR? | phase 0 | Yes, Linux only |
| Q-02 | Publish the image to GitHub Container Registry on a `v*` tag? | phase 3 | Yes, `ghcr.io/dankennedy/litecom`, amd64 and arm64 |

## Architecture

| # | Question | Blocks | Recommended default |
|---|---|---|---|
| Q-10 | Storage: SQLite as the default with PostgreSQL optional, as in plan 001? | phase 0 | Yes; PostgreSQL in phase 4 |
| Q-11 | Wire encoding: JSON with permessage-deflate, MessagePack only if measurements justify it? | phase 0 | JSON |
| Q-12 | Resume model: per-channel sequence for ordering plus a per-user change cursor for resume? | phase 1 | Yes |
| Q-13 | Confirm the footprint targets in plan 001 §Deployment (image under ~30 MB, idle RSS under ~50 MB), or adjust. | phase 0 | As written |
| Q-14 | Minimum hardware to support, for example a Raspberry Pi or a small VM? Drives arm64 builds and budgets. | phase 0 | 1 vCPU, 512 MB RAM, amd64 and arm64 |

## Features

| # | Question | Blocks | Recommended default |
|---|---|---|---|
| Q-20 | Threads: Slack-style single-level threads, or Zulip-style topics? | phase 2 | Slack-style |
| Q-21 | Encryption: TLS only, encrypted data volume, or end-to-end (breaks server-side search and webhooks)? | phase 1 | TLS only; at-rest left to the host |
| Q-22 | Accounts: admin-issued invite links only, or open sign-up with a domain or code? | phase 1 | Invite links only |
| Q-23 | Message history retention: keep forever by default, with optional per-channel limits? | phase 4 | Keep forever |
| Q-24 | Guest (single-channel) accounts needed? | phase 4 | Not in v1 |

## Clients

| # | Question | Blocks | Recommended default |
|---|---|---|---|
| Q-40 | Web client framework: Vue 3 or a smaller one (Svelte, Solid)? | phase 3 | Svelte, for bundle size |
| Q-41 | Desktop: wrap the web client with Tauri, or no desktop app until asked? | later | Tauri, after the web client |
| Q-42 | TUI language: Go (sharing the protocol package with the server) or another? | phase 4 | Go with Bubble Tea |

## Answered

| # | Answer (owner, 2026-12-09) | Recorded in |
|---|---|---|
| Q-90 | Backend language: Go | decision 0001 |
| Q-91 | MVP scope: the proposed core | decision 0002 |
| Q-92 | Public repository under `dankennedy`, MIT licence as in the owner's other projects | decision 0003 |
