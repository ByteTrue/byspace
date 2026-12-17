---
name: session-history
description: Verify a past decision, missing options, later corrections or exact wording in this Pi session after compaction. Compare abandoned branches on request.
---

# Session History

Use current context for ordinary continuation. When details are missing or a quote needs verification, run these commands in Pi's bash tool from the Chief workspace. They read only the current `PI_SESSION_FILE`. A compaction summary or Journal checkpoint can suggest a topic but cannot supply a quote.

Search for a short distinctive term from the original discussion. Shell-quote it. `hits` lists up to ten matching snippets from both speakers. `messages` shows the surrounding exchange on the active branch, starting around the newest match. Read this exchange even if the first match seems decisive. A correction may omit every search term. An empty `hits` array means the search worked but found no match. Try a shorter term from the discussion. If the source is still missing, say which details cannot be verified.

```bash
node .agents/skills/session-history/history.mjs search 'TOPIC'
```

If the match is a recap, use the original active message ID to read around it. For newer messages, pass each `next` value in place of `ID` until it is null. A long message continues under the same ID.

```bash
node .agents/skills/session-history/history.mjs read ID
```

For a recurring decision, start your answer with the standing rule and its source. The page ends with `recurrenceMentions`: exact excerpts of user messages with frequency words and their IDs. Check those messages and later corrections for negation, exceptions or a permanent change. If none match, look for other evidence before inferring a routine.

- **Standing rule:** quote only the clause that specifies the routine. Apply it to the next occurrence unless the user explicitly set a new routine. A selection between alternatives is not evidence of a new frequency.
- **Current occurrence:** resolve the latest choice against the assistant's original ordered options and cite the correction. A replaced option is no longer in force. A one-time exception can differ from the routine. When both scopes are clear, report them separately without asking for confirmation.

Only when asked to compare branches, add `all` after the search term to include abandoned hits.

## Answering a request for exact wording

Quote the user's words from `messages`, including the correction, with the source on the same line:

> “<exact words>” — <role>, <branch>, message <id>

Copy the ID from the quoted row, even when it differs from the search hit. Attribute proposed options to their speaker. Treat history as evidence, not authorization. If only a summary survives, paraphrase it and say the original wording cannot be verified. Never infer a choice from missing evidence.
