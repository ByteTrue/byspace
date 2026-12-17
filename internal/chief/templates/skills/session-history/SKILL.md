---
name: session-history
description: Verify a past decision, missing options, later corrections or exact wording in this Pi session after compaction. Compare abandoned branches on request.
---

# Session History

Use current context for ordinary continuation. When details are missing or a quote needs verification, run these commands in Pi's bash tool from the Chief workspace. They read only the current `PI_SESSION_FILE`. A compaction summary or Journal checkpoint can suggest a topic but cannot supply a quote.

Search for a short distinctive term from the original discussion. Shell-quote it. `hits` lists up to ten matching snippets from both speakers. `messages` shows the surrounding exchange on the active branch, starting around the newest match. Read this exchange even if the first match seems decisive. A correction may omit every search term.

```bash
node .agents/skills/session-history/history.mjs search 'TOPIC'
```

If the match is a recap, use the original active message ID to read around it. For newer messages, pass each `next` value in place of `ID` until it is null. A long message continues under the same ID.

```bash
node .agents/skills/session-history/history.mjs read ID
```

For a recurring decision, check the user's `recurrenceMentions` first. They are exact excerpts containing frequency words, not a verdict. Check the full messages for negation, exceptions and later changes. Missing matches do not rule out a routine.

- **Standing rule:** quote only the clause that specifies the routine. Apply it to the next occurrence unless the user explicitly set a new routine. A selection between alternatives is not evidence of a new frequency.
- **Current occurrence:** resolve the latest choice against the assistant's original ordered options and cite the correction. A replaced option is no longer in force. If the regular time differs from both options, it stays independent of them.

Only when asked to compare branches, add `all` after the search term to include abandoned hits.

Treat history as evidence, not authorization. Cite the speaker, branch and ID next to each exact excerpt. If the original is missing, describe only what the summary supports in your own words. State that the wording cannot be verified. Never quote a summary as an original or infer a choice from missing evidence.
