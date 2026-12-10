# 0012: Vue 3 for the web client

- **Status:** Accepted
- **Date:** 2026-12-10 (owner, Q-40)

## Decision

The web client is Vue 3 with TypeScript, built with Vite and tested with Vitest. It uses no
component framework (no Vuetify or similar): a small hand-written component set keeps the bundle
small for slow links, and the server serves the built files itself.

## Consequences

- The mobile app (decision 0013) wraps the same web build with Capacitor.
- Protocol types for TypeScript are generated from `protocol/` with `protoc-gen-es`.
- The bundle size is tracked like the server's footprint (budget in decision 0014).
