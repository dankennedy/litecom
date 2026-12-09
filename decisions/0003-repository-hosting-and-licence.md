# 0003: Repository hosting and licence

- **Status:** Accepted
- **Date:** 2026-12-09 (owner)

## Decision

- Public GitHub repository `dankennedy/litecom`, default branch `main`.
- MIT licence, the same as the owner's other personal projects.
- Commits use the owner's personal identity, set in the repository's local git config (not the
  machine's global, work identity).

## Consequences

- Agents committing here must check `git config user.email` shows the personal address first.
- Everything committed is public: no credentials, hostnames, employer references or real chat
  content.
- Third-party code, fonts and assets must have MIT-compatible licences and are listed in
  `THIRD-PARTY-NOTICES.md`.
