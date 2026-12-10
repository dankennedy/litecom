# Development

## Prerequisites

- Go, at the version in `go.mod`.
- Docker, for building and running the image.
- Node (version in CI) for the web client and for generating its protocol code.
- `buf` and `protoc-gen-go` run through `go tool`, pinned in `tools/go.mod` and `go.mod`;
  `protoc-gen-es` comes from `clients/web/node_modules`.

## Build, run, test

```sh
go build ./...
go run ./cmd/litecomd                      # listens on :8080, data in ./data
go test ./...                              # includes the storage conformance suite
go test -run '^$' -bench . ./internal/store/sqlite/ ./internal/chat/
```

Configuration is by environment variable; the full list is at the top of
`cmd/litecomd/main.go`. The main ones: `LITECOM_ADDR` (default `:8080`), `LITECOM_DATA_DIR`
(default `./data`), `LITECOM_PUBLIC_URL` (used in setup and invite links), `LITECOM_TLS_CERT` and
`LITECOM_TLS_KEY`, and the optional `LITECOM_SMTP_*` relay for invite emails.

## First start

With an empty database the server logs a warning with `setup_url` and `setup_token`. Until the web
client exists, create the admin with the API:

```sh
curl -H 'Content-Type: application/json' \
  -d '{"setupToken":"<token>","username":"admin","password":"<at least 8 characters>"}' \
  http://localhost:8080/v1/auth/setup
```

A restart before setup issues a new token; the old one stops working.

## Web client

See [clients/web/README.md](../clients/web/README.md). For a local server with the real client,
run `npm run build && npm run embed` in `clients/web`, then build `litecomd`; without that the
server serves a placeholder page. `npm run dev` gives hot reload against a running `litecomd`.

## Protocol

The schema is in `protocol/` (see [protocol/README.md](../protocol/README.md)). After changing a
`.proto` file:

```sh
go tool -modfile=tools/go.mod buf format -w
go tool -modfile=tools/go.mod buf lint
go tool -modfile=tools/go.mod buf generate   # writes gen/, which is committed
```

`protoc-gen-go` is a tool of the main module, so the generator always matches the protobuf runtime
the server links. `buf` lives in a separate tools module so its many dependencies stay out of the
server's module graph.

## Delivery guarantees harness

`internal/harness` runs as part of `go test ./...` (skipped with `-short`). It takes flags after
`-args`: `-seed` (default 1; 0 picks one and logs it), `-users`, `-messages`, `-restarts`,
`-lost-acks` and `-cut-every`. Goroutine scheduling varies between runs, so a seed fixes the
workload and fault choices but not every interleaving; run several seeds when changing the
message path:

```sh
for s in $(seq 1 20); do go test -count=1 ./internal/harness -args -seed=$s || break; done
```

## Docker image

```sh
docker build -t litecom:dev --build-arg VERSION=dev .
docker run -p 8080:8080 -v litecom-data:/data litecom:dev
```

The image is distroless with no shell; `litecomd healthcheck` is its health check.

## Storage

Every `store.Store` implementation must pass `storetest.Run`; see
`internal/store/sqlite/sqlite_test.go` for how an implementation wires it in.
