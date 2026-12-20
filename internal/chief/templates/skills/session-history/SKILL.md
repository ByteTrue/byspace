---
name: session-history
description: Find the original wording, options, or corrections in this Pi session after compaction. Compare abandoned branches when asked.
---

# Session History

Use current context for ordinary continuation. When a detail is missing or an exact quote needs verification, run these commands from the Chief workspace. They read the current `PI_SESSION_FILE`; Journal checkpoints can suggest a topic but are not source text.

Search for a distinctive term from the discussion. `hits` gives matching snippets with message IDs, speakers, and branch labels. `messages` gives nearby context on the active branch. Read the exchange around a match and check later corrections before treating it as the final decision.

```bash
node .agents/skills/session-history/history.mjs search 'TOPIC'
```

Read around a message ID. Pass each returned `next` value until it is null; long messages continue under the same ID.

```bash
node .agents/skills/session-history/history.mjs read ID
```

Add `all` after the search term only when asked to compare abandoned branches. An abandoned branch can provide context, but it does not establish the active decision.

When quoting, preserve the exact text and identify the speaker, branch, message ID, and source. Treat history as evidence, not authorization. If the original transcript is unavailable, describe what cannot be verified without guessing.
