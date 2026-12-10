# 0014: A format-as-you-type message editor

- **Status:** Accepted
- **Date:** 2026-12-10 (owner chose this over a toolbar on a plain text box)

## Decision

The web client composes and edits messages in a Tiptap (ProseMirror) editor that shows formatting
as it is typed, with a toolbar, keyboard shortcuts, Markdown-style typing shortcuts, `@` and `/`
suggestions and an emoji picker. Messages are still sent as the protocol's Markdown subset: the
editor converts to and from it, so the server and other clients are unaffected.

The Markdown subset gains backslash escapes (so a typed `*` stays a `*`) and `---` dividers.

## Consequences

- The web bundle budget rises from 150 to 250 KiB gzipped. The chat screen and editor load as a
  separate download (about 178 KiB), so the sign-in screen stays near 35 KiB; returning visits use
  the browser cache because assets are cached forever.
- The conversion round trip is a correctness surface, covered by tests in
  `clients/web/src/ui/editor/convert.test.ts`.
- On phones (the future Capacitor app), editor keyboard behaviour needs its own check.
