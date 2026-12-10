# 004: Phase 3, the web client

- **Status:** Accepted (2026-12-10): the owner chose Vue 3 (decision 0012), the `clients/` layout
  (decision 0013), and asked to continue. Q-43 and Q-44 proceed on their defaults.
  **Implemented** 2026-12-10 in PRs #9 to #12; see §7.
- **Scope:** a browser client covering the MVP feature table, served by the server, plus passkeys
  (decision 0010). The Capacitor mobile wrapper, TUI and Avalonia desktop are later phases.
- **Exit criterion:** a small team can use litecom day to day in a browser: sign up from an
  invite, chat in channels, DMs and threads, react, mention, run commands, see presence and
  unread state, and recover cleanly from dropped connections and reloads.

## 1. Layout and build

- `clients/web`: Vite, Vue 3, TypeScript, Vitest. Protocol types come from `protoc-gen-es`
  (`@bufbuild/protobuf`), generated into `clients/web/src/gen` by `buf generate` with a second
  `buf.gen.yaml` entry.
- The server embeds the built files (`go:embed`) and serves them at `/` with the right caching:
  hashed assets immutable, `index.html` never cached. A committed placeholder page lets the server
  build without Node; the Docker image builds the real client in a Node stage.
- CI gains a web job: type-check (`vue-tsc`), unit tests, build, and a 150 KiB gzipped bundle budget.

## 2. Client core (TypeScript, no Vue)

A port of `clients/go/client`'s delivery rules, kept framework-free so the mobile app and tests
can use it directly:

- connection with jittered reconnect, `Hello`/`Welcome`, close code 4001 → sign-in page;
- outbox retried by `client_msg_id` in order, persisted in `localStorage` so a reload does not lose
  unsent messages;
- per-channel logs with gap fill, folding edits, deletes and reactions into message state;
- **fresh start:** a page load has no history, so it asks for no replay and loads each channel's
  latest page lazily, paging backwards on scroll. This needs a small protocol addition:
  `Hello.skip_replay` (compatible), so a fresh client does not receive up to 10,000 events;
- read markers, mention counts, presence, typing nothing (typing indicators are v1).

## 3. Screens

- **Setup** (`/setup#token`), **invite** (`/invite#token`), **sign in**; session token in
  `localStorage`.
- **Main:** sidebar (channels with unread and mention badges, DMs with presence, channel browser),
  message list (grouped by author and time, markdown rendered from the protocol's subset with no
  raw HTML, attachments, reactions bar, "N replies" link), composer (Enter sends, Shift+Enter new
  line, `@` mention and `/` command autocomplete, edit last message with Up), thread panel, channel
  header with topic and members.
- **Profile:** display name, avatar upload. **Admin:** invites and integrations.
- Browser notifications for mentions and DMs per notify level, once permission is granted (Q-44).
- Avatars are fetched with the session and shown via blob URLs (decision on Q-31).
- Strings live in one module, English only (Q-43). Light and dark themes follow the OS.

## 4. Passkeys (decision 0010)

- Server: `github.com/go-webauthn/webauthn`; registration for signed-in users and sign-in with a
  passkey, with the relying-party id from `LITECOM_PUBLIC_URL`. Credentials in a new table.
- Client: "Add a passkey" in the profile, "Sign in with a passkey" on the sign-in page, shown only
  in a secure context. Passwords remain (Q-28 default).

## 5. Delivery order

| PR | Content |
|---|---|
| 3a | `clients/` layout (move the Go client), web scaffold, TS protocol generation, server embedding, Docker Node stage, CI web job |
| 3b | TypeScript client core with unit tests against a real server; `Hello.skip_replay` |
| 3c | Screens: sign-in flows, sidebar, messages, composer, threads, reactions, profile, notifications |
| 3d | Passkeys; admin pages for invites and integrations |

## 6. Testing

- Core: Vitest against a real `litecomd` started by the test (Go binary built once), exercising
  reconnects and the outbox, as the Go harness does.
- Components: Vitest with Vue Test Utils in jsdom for rendering and interaction.
- A manual check in a real browser before the phase closes, recorded in the session log.

## 7. Outcome (2026-12-10)

- The web client covers the MVP feature table. Its core is tested against a real `litecomd` in CI,
  its components in jsdom, and it was checked by hand in Chrome against a local server (setup, a
  channel, Markdown, `/me`, a reaction, a thread reply, and an outage while sending).
- Passkeys are tested end to end with a software authenticator: register, username-less sign-in,
  refusing unknown keys, single-use challenges, removal. They have not been tried with a real
  authenticator in a browser, which needs HTTPS and a domain.
- The admin integrations dialog was not checked by hand; the endpoints it calls are tested.
- Deviation: `skip_replay` was added to the protocol (§2), and sent messages stay "pending" until
  their own event arrives, because the server acks first.
