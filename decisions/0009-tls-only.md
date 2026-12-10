# 0009: TLS in transit; no application-level encryption at rest or end to end

- **Status:** Accepted
- **Date:** 2026-12-10 (owner, Q-21)

## Decision

litecom encrypts traffic with TLS, either terminated by the server (certificate and key files) or
by a reverse proxy in front of it. It does not encrypt the database itself and does not offer
end-to-end encryption. Encrypting stored data is left to the host (encrypted disk or volume).

## Consequences

- Server-side search, webhooks and slash commands stay possible.
- Deployment docs must say how to enable TLS and why plain HTTP is only for trusted networks.
- Passkeys (decision 0010) additionally need a certificate browsers trust and a domain name.
