# 0010: Local accounts, setup URL, invite links, passwords and passkeys

- **Status:** Accepted
- **Date:** 2026-12-10 (owner, Q-22, Q-25, Q-26)

## Context

litecom is meant for use during major outages, so depending on a central identity provider is a
risk. SSO may be considered later.

## Decision

- **Accounts are local** to the litecom server.
- **First admin:** when the server starts with an empty database it logs a one-time setup URL
  (valid 24 hours). Whoever can read the server's logs opens it and creates the admin account.
- **Invites:** admins create invite links for an email address. The recipient opens the link, sets
  a password or registers a passkey, and is signed in.
- **Email is optional.** If SMTP is configured, the server emails the link; otherwise, or if
  sending fails, the admin copies the link and shares it another way. Email is likely to be down in
  the outages litecom is for, so it can never be the only path.
- **Sessions** last 30 days and are extended on use.
- **SSO** is out of scope for now.

## Consequences

- Passwords are always available. Passkeys (WebAuthn) only work over HTTPS with a trusted
  certificate and a domain name, not a bare IP address, and terminal clients cannot use them.
- Accounts are identified by username; the email address is kept for invites only.
- Passkeys shipped with the web client (phase 3, 2026-12-10): username-less sign-in, enabled only
  when `LITECOM_PUBLIC_URL` names a domain; phase 1 shipped password sign-in.
