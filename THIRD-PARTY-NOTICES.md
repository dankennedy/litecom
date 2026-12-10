# Third-party notices

litecom is licensed under the MIT License (see [LICENSE](./LICENSE)). The server binary includes
the following Go modules, each under its own licence. Regenerate the list after dependency
changes with `go version -m <binary>`.

| Module | Licence | Notes |
|---|---|---|
| [modernc.org/sqlite](https://gitlab.com/cznic/sqlite) | BSD-3-Clause | Pure-Go translation of SQLite, which is public domain. |
| modernc.org/libc, modernc.org/mathutil, modernc.org/memory | BSD-3-Clause | Runtime support for modernc.org/sqlite. |
| [google.golang.org/protobuf](https://github.com/protocolbuffers/protobuf-go) | BSD-3-Clause | Protocol Buffers runtime for the generated code in `gen/`. |
| [github.com/coder/websocket](https://github.com/coder/websocket) | ISC | WebSocket server and test client. |
| [github.com/go-webauthn/webauthn](https://github.com/go-webauthn/webauthn), github.com/go-webauthn/x | BSD-3-Clause | Passkeys (WebAuthn). |
| [github.com/google/go-tpm](https://github.com/google/go-tpm) | Apache-2.0 | TPM attestation formats, via go-webauthn. |
| [github.com/google/uuid](https://github.com/google/uuid) | BSD-3-Clause | Via go-webauthn and modernc.org/sqlite. |
| github.com/fxamacker/cbor/v2, github.com/x448/float16, github.com/go-viper/mapstructure/v2, github.com/golang-jwt/jwt/v5, github.com/philhofer/fwd, github.com/tinylib/msgp | MIT | Via go-webauthn. |
| [github.com/pion/webrtc/v4](https://github.com/pion/webrtc) and its modules (datachannel, dtls, ice, interceptor, logging, mdns, randutil, rtcp, rtp, sctp, sdp, srtp, stun, transport, turn) | MIT | The media relay for calls (decision 0015). |
| [github.com/wlynxg/anet](https://github.com/wlynxg/anet) | BSD-3-Clause | Network interface listing, via Pion. |
| [golang.org/x/crypto](https://cs.opensource.google/go/x/crypto) | BSD-3-Clause | Argon2id password hashing. |
| [golang.org/x/image](https://cs.opensource.google/go/x/image) | BSD-3-Clause | WebP decoding and image scaling for avatars. |
| [golang.org/x/time](https://cs.opensource.google/go/x/time) | BSD-3-Clause | Rate limiting. |
| [golang.org/x/sys](https://cs.opensource.google/go/x/sys) | BSD-3-Clause | |
| [github.com/dustin/go-humanize](https://github.com/dustin/go-humanize) | MIT | |
| [github.com/mattn/go-isatty](https://github.com/mattn/go-isatty) | MIT | |
| [github.com/ncruces/go-strftime](https://github.com/ncruces/go-strftime) | MIT | |
| [github.com/remyoudompheng/bigfft](https://github.com/remyoudompheng/bigfft) | BSD-3-Clause | |

The web client bundle (served by the server) includes:

| Package | Licence |
|---|---|
| [vue](https://github.com/vuejs/core) | MIT |
| [@bufbuild/protobuf](https://github.com/bufbuild/protobuf-es) | Apache-2.0 |

Test-only: [github.com/descope/virtualwebauthn](https://github.com/descope/virtualwebauthn) (MIT), a
software authenticator for passkey tests.

Build-time tools that are not distributed: [buf](https://github.com/bufbuild/buf) (Apache-2.0) and
`protoc-gen-go` (BSD-3-Clause), and the web client's development dependencies (Vite, TypeScript,
Vitest and `protoc-gen-es`).

The container image is based on Google's distroless `static-debian12` image, whose packages carry
their own licences.
