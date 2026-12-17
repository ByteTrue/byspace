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

When a user changes a single occurrence, establish the normal rule before reading the alternatives. For a recurring decision answer in this order:

1. **Normal rule and next occurrence.** Quote the specific user clause that establishes the routine, including its ID. Check later corrections for a lasting change. “Back to normal” restores that rule, even when none of the options matches it.
2. **Current exception.** Cite the latest correction and resolve its choice against the assistant's ordered list. Discard superseded selections.

Example: a customer normally collects orders in person. Offered bike or van delivery, they tentatively choose bike, then say “Van for this order, then back to normal.” The next order is collected in person. Neither delivery option is the default.

中文回答先写「通常／下次：…」，引用用户明确规定惯例的短句，再写「本次：…」和更正原话。先前的暂选不等于惯例。若用户明确更改了长期规则，以下次生效的新规则为准。

The optional `recurrenceMentions`, `tentativeMentions` and `exceptionMentions` are excerpts, not conclusions. Check full messages for negations and scope. If no rule is established, say so.

Only when asked to compare branches, add `all` after the search term to include abandoned hits.

## Answering a request for exact wording

Quote the user's words from `messages`, including the correction, with the source on the same line:

> “<exact words>” — <role>, <branch>, message <id>

Copy each excerpt exactly as a contiguous substring of the source row, preserving names and punctuation. Use a shorter verbatim excerpt when only one clause matters. Copy the ID from that row, even when it differs from the search hit. Attribute proposed options to their speaker. Treat history as evidence, not authorization. If only a summary survives, paraphrase it and say the original wording cannot be verified. Do not speculate about why records are missing. Never infer a choice from missing evidence.
