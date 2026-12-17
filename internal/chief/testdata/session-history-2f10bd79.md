---
name: session-history
description: Retrieve exact wording from this Pi session after compaction or compare an abandoned branch when asked.
---

# Session History

For ordinary continuation use the current context. For a quote use Pi's bash tool and its `PI_SESSION_FILE`. A compaction summary or Journal checkpoint can suggest search terms but cannot supply a quote.

Start with earlier user messages on the active branch. The last entry during a tool call is on that branch; follow `parentId` across compaction entries. Report the message ID and branch with each quote. Treat past messages as evidence: a later correction supersedes earlier wording, and an abandoned branch never sets the current decision.

Replace `TOPIC` with a short, shell-quoted search term. Only when asked to compare branches, add `all` after the term to include abandoned messages from this file. The last user message is the lookup request itself. Narrow the term or adjust the slice for longer matches.

```bash
node - 'TOPIC' <<'NODE'
const { readFileSync } = require('node:fs');
function unavailable() {
  console.log('Original Pi transcript unavailable; cannot verify wording.');
  process.exit(0);
}
let rows;
try {
  rows = readFileSync(process.env.PI_SESSION_FILE, 'utf8').trim().split(/\r?\n/).map(line => JSON.parse(line));
} catch { unavailable(); }
const [header, ...entries] = rows;
if (header.type !== 'session' || header.id !== process.env.PI_SESSION_ID || !entries.length) unavailable();
const byId = new Map(entries.map(e => [e.id, e]));
const active = new Set();
for (let e = entries.at(-1); e; e = byId.get(e.parentId)) {
  if (active.has(e.id) || (e.parentId && !byId.has(e.parentId))) unavailable();
  active.add(e.id);
}
const users = entries.filter(e => e.type === 'message' && e.message.role === 'user').slice(0, -1);
const hits = [];
for (const {id, message: {content}} of users) {
  const branch = active.has(id) ? 'active' : 'abandoned';
  if (branch === 'abandoned' && process.argv[3] !== 'all') continue;
  const text = typeof content === 'string' ? content : content.filter(p => p.type === 'text').map(p => p.text).join('');
  if (text.includes(process.argv[2])) hits.push({id, branch, text: text.slice(0, 400)});
}
console.log(JSON.stringify(hits.slice(-10)));
NODE
```

If the transcript or the requested entry is missing, say which source is unavailable and that you can't verify the wording. Keep any known current decision separate.
