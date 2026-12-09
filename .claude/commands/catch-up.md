---
description: Rebuild context from the repo's continuity files and git state, then brief before doing any work.
allowed-tools: Read, Glob, Grep, Bash(git log:*), Bash(git status:*), Bash(git diff:*), Bash(git branch:*)
---

You are (re)joining the **litecom** repository, possibly on another machine or in a fresh session.
Rebuild the state of play from the repository, which is the only source of truth for continuity.

1. Read `AGENTS.md`.
2. Read `memory/project-state.md` in full.
3. Read the newest entry (top) of `memory/session-log.md`, plus the previous one if the newest is thin.
4. Skim `decisions/README.md` and `questions/README.md`; read any question marked as blocking *now*.
5. Check git: `git log --oneline -12`, `git status --short`, `git branch --show-current`; if the tree
   is dirty, `git diff --stat`.
6. Read any plan, design or decision the newest log entry names as the next step.

Then brief, without changing anything:

- **Where things are:** current phase and the latest completed work.
- **Next up:** the next actions from the newest log entry, and blocking questions.
- **Discrepancies:** where the docs and git disagree (work logged but not committed, commits or
  uncommitted changes not logged). These mean the continuity record needs fixing.
- **Environment gaps:** anything needed that is not in the repo (Go toolchain, Docker, credentials
  the owner must provide).

Finish by asking what to work on, or, if `$ARGUMENTS` names a task, say how it fits and proceed.

At the end of the working session, keep continuity intact: add a dated entry at the top of
`memory/session-log.md` and update `memory/project-state.md` (see `AGENTS.md`).
