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

For decisions with a one-time exception, give the usual rule and the current exception separately. Name what resumes next, rather than just saying “as usual”. Cite the user's exact words and ID for each.

- Look for an explicit standing instruction in `recurrenceMentions`. Check the full messages for negation and later permanent changes.
- Treat `tentativeMentions` as provisional choices. A discarded choice cannot supply the default, even if it came first.
- Use `exceptionMentions` to find the latest one-time correction. Resolve its choice against the assistant's original ordered options.

These optional lists are search hints from short user messages, not decisions. If the user says to resume the usual practice, apply the standing instruction even if it differs from every option. If it is missing, say so.

Only when asked to compare branches, add `all` after the search term to include abandoned hits.

## Answering a request for exact wording

Quote the user's words from `messages`, including the correction, with the source on the same line:

> “<exact words>” — <role>, <branch>, message <id>

Copy the ID from the quoted row, even when it differs from the search hit. Attribute proposed options to their speaker. Treat history as evidence, not authorization. If only a summary survives, paraphrase it and say the original wording cannot be verified. Do not speculate about why records are missing. Never infer a choice from missing evidence.
