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

For a temporary exception, report two distinct facts, with the user's evidence for each:

1. **通常／下次 (normal practice):** Start by quoting the specific clause in `routineEvidence`. Check the surrounding messages for negation or a later permanent change. If the user says to resume normal practice, state that rule explicitly. Do not choose from a list of alternatives for this part.
2. **本次 (this occurrence):** Quote the correction. Quote the original options with their source ID before resolving an ordinal choice. Copy the selected value from that quote, including every digit and unit. Check it against the source before answering. A superseded tentative choice is no longer in force.

“照旧”恢复的是用户明确说过的惯例。先把惯例那一句单独摘出来，再看这次的候选项。两者可以完全不同。只有用户明确更改长期规则，才用新规则替换原来的惯例。

The optional evidence lists are exact excerpts from short user messages, not decisions. Check the full exchange, including later corrections. If the routine is unknown, say so.

Only when asked to compare branches, add `all` after the search term to include abandoned hits.

## Answering a request for exact wording

For every quote, copy the source label first, then the exact words from that row of `messages`. Include the latest correction even if it did not match the search. 中文引文也要标明说话人、分支和消息 ID。

> <role> · <branch> · <id>: “<exact words>”

Copy the ID and a contiguous excerpt from the same row, preserving names and punctuation. Attribute proposed options to their speaker. Treat history as evidence, not authorization.

Once the active exchange and later corrections are verified, answer with the decision and its sources. Stop there. Before claiming something is missing, check the actual words in every row you cite. A search for a different term cannot invalidate a source you already read.

If only a summary survives, say which details cannot be verified. Describe the gist without quotation marks, a message ID, or a guess about why the original is missing. Never infer a choice from missing evidence.
