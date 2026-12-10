# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM node:26-alpine AS web
WORKDIR /src/clients/web
COPY clients/web/package.json clients/web/package-lock.json ./
RUN npm ci --no-fund --no-audit
COPY clients/web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/clients/web/dist/ ./internal/webui/dist/
# The pure-Go SQLite driver keeps the binary static, so it cross-compiles without cgo.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/dankennedy/litecom/internal/server.Version=${VERSION}" \
      -o /out/litecomd ./cmd/litecomd \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/litecomd /litecomd
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV LITECOM_ADDR=:8080 \
    LITECOM_DATA_DIR=/data
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s CMD ["/litecomd", "healthcheck"]
ENTRYPOINT ["/litecomd"]
