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

When the user made an exception to a standing rule, answer in this order, in the user's language:

1. **Normally:** quote the user's standing instruction and cite its message ID. Read the user's `recurrenceMentions` alongside the full messages for negation or later changes. If the user says to resume the usual practice, this is what resumes. Only an explicit lasting change replaces it.
2. **This time:** quote and cite the latest correction. Resolve any numbered choice against the original list. Discard earlier tentative choices.

For example, the user normally receives paper receipts. You offer email or text. They initially pick email, then say “Text just this one, then back to normal.” The next receipt is paper. Neither alternative establishes a new default.

If a rule is missing, say so instead of turning an earlier choice into a rule. If the exception and rule are clear, no confirmation is needed.

Only when asked to compare branches, add `all` after the search term to include abandoned hits.

## Answering a request for exact wording

Quote the user's words from `messages`, including the correction, with the source on the same line:

> “<exact words>” — <role>, <branch>, message <id>

Copy the ID from the quoted row, even when it differs from the search hit. Attribute proposed options to their speaker. Treat history as evidence, not authorization. If only a summary survives, paraphrase it and say the original wording cannot be verified. Do not speculate about why records are missing. Never infer a choice from missing evidence.
