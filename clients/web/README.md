# litecom web client

Vue 3 and TypeScript, built with Vite (decision 0012).

```sh
npm ci
npm run dev        # Vite dev server; proxies /v1, /hooks and /version to litecomd on :8080
npm test           # Vitest
npm run typecheck
npm run build      # into dist/
npm run size       # fails over the gzipped bundle budget
npm run embed      # copy dist/ into internal/webui/dist for a local litecomd build
```

Protocol types in `src/gen` are generated from `protocol/` by `buf generate` at the repository
root (it runs `protoc-gen-es` from this folder's `node_modules`, so run `npm ci` here first).
User-visible strings live in `src/strings.ts`.
