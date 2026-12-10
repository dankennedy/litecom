# Clients

Every litecom client lives here (decision 0013). They all speak the protocol in
[`protocol/`](../protocol/README.md) and must follow its delivery rules.

| Path | Client | Status |
|---|---|---|
| [`web/`](./web) | Browser client: Vue 3, TypeScript, Vite (decision 0012). Served by `litecomd`. | Phase 3 |
| `mobile/` | iOS and Android app: Capacitor wrapping the web build. | Planned |
| [`go/client/`](./go/client) | Go client library implementing the delivery rules; used by the harness, the TUI and bots. | Done |
| `tui/` | Terminal client, Go on `go/client` by default (Q-42). | Planned |
| `desktop/` | Native desktop client in Avalonia (.NET). | Planned |

## Adding a client

1. **Generate protocol code** for the language by adding a plugin to the root `buf.gen.yaml`
   (Go and TypeScript are there now; C# uses `protocolbuffers/csharp`). Commit the output and add
   its path to CI's "generated code is up to date" check.
2. **Implement the delivery rules** in `protocol/README.md`: an outbox retried by `client_msg_id`
   in order and never past a send waiting to retry; per-channel `seq` with gap fill; resume by
   `pos` (or `skip_replay` for a client without local history); `Welcome.memberships` as the
   truth; stop reconnecting only on close code 4001. `go/client` is the reference implementation
   and the shortest route to a correct client.
3. **Prove it** with tests against a real `litecomd`, including dropped connections. A new core
   that implements the delivery rules itself should get a fault test in the style of
   `internal/harness`.
4. **Wire it into CI** as its own job, and list it in the table above and in `AGENTS.md`.
