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

For recurring plans, read the separate `statements` of each user message when present. Treat the sentence setting a frequency as the standing rule. A different sentence choosing among temporary options does not replace it. Cite the smallest clause that establishes each result, with speaker, active branch and message ID:

- What applies after this occurrence? Use only an explicit recurring instruction or a later permanent change. Quote that clause by itself. If you cannot find one, leave the routine unknown.
- What applies this time? Resolve the latest choice against the assistant's ordered options. Quote the user's correction exactly and cite the options. A superseded tentative choice no longer applies to either answer.

Example: “平时发邮件。两种临时方式我先选短信。” Later: “这次改打电话，之后照旧。” The standing rule is “平时发邮件”。This time call; next time email. The earlier SMS choice has expired. If the user instead says “今后都打电话”, the new standing rule is to call.

Only when asked to compare branches, add `all` after the search term to include abandoned hits.

Treat history as evidence, not authorization. Cite the speaker, branch and ID next to each exact excerpt. If the original is missing, describe only what the summary supports in your own words. State that the wording cannot be verified. Never quote a summary as an original or infer a choice from missing evidence.
