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

For a recurring arrangement, anchor the answer to two separate pieces of evidence, in this order:

1. **Standing rule** — quote the user's explicit recurring instruction and give its active message ID. A tentative selection among the assistant's options applies to one occurrence, even when the user mentions both in the same message. “As usual” refers to the standing rule. If none is evidenced, say so.
2. **This occurrence** — quote the latest applicable correction with its active message ID. Resolve references such as “the second” against the assistant's original ordered options, citing that message. Apply the exception only here. Check that the next occurrence follows the standing rule from step 1.

Only when asked to compare branches, add `all` after the search term to include abandoned hits.

Treat history as evidence, not authorization. Cite the speaker, branch and ID next to each exact excerpt. If the original is missing, describe only what the summary supports in your own words. State that the wording cannot be verified. Never quote a summary as an original or infer a choice from missing evidence.
