# Development

## Prerequisites

- Go, at the version in `go.mod`.
- Docker, for building and running the image.
- Nothing else: `buf` and `protoc-gen-go` run through `go tool`, pinned in `tools/go.mod` and
  `go.mod`.

## Build, run, test

```sh
go build ./...
go run ./cmd/litecomd                      # listens on :8080, data in ./data
go test ./...                              # includes the storage conformance suite
go test -run '^$' -bench . ./internal/store/sqlite/
```

Configuration is by environment variable: `LITECOM_ADDR` (default `:8080`) and
`LITECOM_DATA_DIR` (default `./data`).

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

## Docker image

```sh
docker build -t litecom:dev --build-arg VERSION=dev .
docker run -p 8080:8080 -v litecom-data:/data litecom:dev
```

The image is distroless with no shell; `litecomd healthcheck` is its health check.

## Storage

Every `store.Store` implementation must pass `storetest.Run`; see
`internal/store/sqlite/sqlite_test.go` for how an implementation wires it in.
