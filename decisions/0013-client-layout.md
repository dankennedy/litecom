# 0013: Clients grouped under clients/, one per platform

- **Status:** Accepted
- **Date:** 2026-12-10 (owner)

## Context

The owner wants room for several clients: browser, terminal, desktop and mobile. Plan 001
suggested wrapping the web client with Tauri for desktop (Q-41).

## Decision

Every client lives under `clients/`:

| Path | Client | When |
|---|---|---|
| `clients/web` | Vue 3 browser client, served by the server (decision 0012) | phase 3 |
| `clients/mobile` | Capacitor app wrapping the web build for iOS and Android | after phase 3 |
| `clients/go/client` | Go client library (the delivery rules), used by the harness, the TUI and bots | exists |
| `clients/tui` | Terminal client; Go on `clients/go/client` is the default (Q-42) | later |
| `clients/desktop` | Avalonia (.NET) desktop client | later |

Desktop is a native Avalonia app instead of a Tauri wrapper (supersedes plan 001's suggestion and
answers Q-41). Every client speaks the same protocol and must follow `protocol/README.md`'s
delivery rules; `clients/README.md` says how to add one.

## Consequences

- Protocol code is generated per language from `protocol/`: Go (`gen/`), TypeScript (web and
  mobile), and C# when the Avalonia client starts.
- The Go client library moves from `client/` to `clients/go/client`.
- Mobile push notifications need Apple and Google services (APNs, FCM) and internet access, so
  the mobile app starts with local notifications while the app is running; remote push is a
  separate decision.
