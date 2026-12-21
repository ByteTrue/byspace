import { readFileSync } from "node:fs";

function unavailable() {
  console.log("Original Pi transcript unavailable. Cannot verify wording.");
  process.exit(0);
}

function readRows(path) {
  try {
    return readFileSync(path, "utf8")
      .trim()
      .split(/\r?\n/)
      .map((line) => JSON.parse(line));
  } catch (error) {
    if (error instanceof SyntaxError) unavailable();
    const unreadable = ["ENOENT", "ENOTDIR", "EISDIR", "EACCES", "EPERM"];
    if (error instanceof Error && unreadable.includes(error.code)) unavailable();
    throw error;
  }
}

function messageText(content) {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) unavailable();
  let text = "";
  for (const part of content) {
    if (typeof part?.type !== "string") unavailable();
    if (part.type !== "text") continue;
    if (typeof part.text !== "string") unavailable();
    text += part.text;
  }
  return text;
}

function activeBranch(entries) {
  const byId = new Map();
  for (const entry of entries) {
    if (typeof entry?.id !== "string" || typeof entry.type !== "string") unavailable();
    if (entry.type === "message" && typeof entry.message?.role !== "string") unavailable();
    byId.set(entry.id, entry);
  }
  // During a bash call the latest append is on the current path, even after /tree.
  const active = new Set();
  for (let entry = entries.at(-1); entry; entry = byId.get(entry.parentId)) {
    if (active.has(entry.id) || (entry.parentId && !byId.has(entry.parentId))) unavailable();
    active.add(entry.id);
  }
  return active;
}

function transcript() {
  const { PI_SESSION_FILE, PI_SESSION_ID } = process.env;
  if (!PI_SESSION_FILE || !PI_SESSION_ID) unavailable();
  const [header, ...entries] = readRows(PI_SESSION_FILE);
  if (header?.type !== "session" || header.id !== PI_SESSION_ID || !entries.length) unavailable();

  const active = activeBranch(entries);
  // Exclude the question driving this lookup and tools already called this turn.
  const end = entries.findLastIndex(
    (e) => active.has(e.id) && e.type === "message" && e.message.role === "user",
  );
  if (end < 0) unavailable();
  return conversationMessages(entries.slice(0, end), active);
}

function visibleMessage(entry, reviews) {
  const { type, id, parentId, message } = entry;
  if (
    type === "custom_message" &&
    entry.customType === "byspace-notification" &&
    entry.display === true
  ) {
    return { role: "assistant", text: messageText(entry.content) };
  }
  if (type !== "message" || message.role !== "user") {
    if (reviews.has(parentId)) {
      reviews.add(id);
      return;
    }
    if (type !== "message" || message.role !== "assistant") return;
  }
  let text = messageText(message.content);
  if (message.role === "user") {
    text = text.replace(
      /\n\n<byspace-system>\n\[BySpace archived Chief checkpoint context\..*\n<\/byspace-system>$/su,
      "",
    );
  }
  if (
    message.role === "user" &&
    text.startsWith("<byspace-system>\n") &&
    text.endsWith("\n</byspace-system>")
  ) {
    if (text.startsWith("<byspace-system>\n[Internal review]\n")) reviews.add(id);
    return;
  }
  return { role: message.role, text };
}

function conversationMessages(entries, active) {
  const messages = [];
  const reviews = new Set();
  for (const entry of entries) {
    const row = visibleMessage(entry, reviews);
    if (row?.text)
      messages.push({
        id: entry.id,
        ...row,
        branch: active.has(entry.id) ? "active" : "abandoned",
      });
  }
  return messages;
}

// Keep each tool result well under Pi's output limit without splitting a surrogate pair.
function boundary(text, index) {
  const c = text.charCodeAt(index);
  return c >= 0xdc00 && c <= 0xdfff ? index - 1 : index;
}

// Copy the user's exact sentences, not interpretations. A sentence may
// contain more than one cue, including a negation or a change of plan.
const scopeCues = {
  tentativeMentions:
    /暂定|暂选|暂时|先选|先用|先按|暂且|\b(?:tentatively|provisionally|for now|initially)\b/iu,
  exceptionMentions:
    /本次|这次|这回|仅限|临时|照旧|恢复|\b(?:this time|just once|one[- ]off|as usual|back to normal)\b/iu,
  routineEvidence:
    /例行|每[週周日天月年季]|每个(?:星期|周|月|季度|工作日)|常规|固定|通常|\b(?:every|usually|normally|regularly|recurring|daily|weekly|monthly|yearly|from now on)\b/iu,
};

function collectScopeCues(evidence, id, text) {
  const sentences = text.split(/(?<=[。！？!?])|(?<=\.)(?=\s)/u).filter(Boolean);
  for (const [key, pattern] of Object.entries(scopeCues)) {
    const excerpts = sentences.filter((s) => pattern.test(s));
    if (excerpts.length === 0 || excerpts.length > 8) continue;
    const rows = (evidence[key] ??= []);
    for (const excerpt of excerpts) rows.push({ id, text: excerpt });
  }
}

function readPage(messages, value) {
  const [id, cursor] = value.split(":");
  const index = messages.findIndex((m) => m.id === id);
  let offset = Number(cursor ?? 0);
  if (
    index < 0 ||
    !Number.isSafeInteger(offset) ||
    offset < 0 ||
    offset >= messages[index].text.length
  ) {
    unavailable();
  }
  const page = [];
  const evidence = {};
  function result(next) {
    // Keep the user's recurring terms apart from provisional choices. A phrase
    // such as “as usual” points back to a rule; it does not establish one.
    const { routineEvidence, ...other } = evidence;
    if (!routineEvidence) return { messages: page, next, ...other };
    return { messages: page, next, ...other, routineEvidence };
  }
  let remaining = 6000;
  const start = cursor === undefined ? Math.max(0, index - 2) : index;
  for (let i = start; i < messages.length; i++) {
    const message = messages[i];
    if (page.length === 6 || remaining < 2) return result(message.id + ":0");
    const end = boundary(message.text, Math.min(message.text.length, offset + remaining));
    const text = message.text.slice(offset, end);
    page.push({ ...message, text });
    if (
      message.role === "user" &&
      offset === 0 &&
      end === message.text.length &&
      text.length <= 800
    ) {
      collectScopeCues(evidence, message.id, text);
    }
    if (end < message.text.length) return result(message.id + ":" + end);
    remaining -= message.text.length - offset;
    offset = 0;
  }
  return result(null);
}

const [command, value, scope] = process.argv.slice(2);
const messages = transcript();
const active = messages.filter((m) => m.branch === "active");
if (command === "search" && value) {
  const source = scope === "all" ? messages : active;
  const hits = source.filter((m) => m.text.includes(value)).slice(-10);
  const snippets = hits.map(({ id, role, branch, text }) => {
    const start = boundary(text, Math.max(0, text.indexOf(value) - 100));
    return { id, role, branch, text: text.slice(start, boundary(text, start + 200)) };
  });
  const context = scope !== "all" && hits.length ? readPage(active, hits.at(-1).id) : {};
  console.log(JSON.stringify({ hits: snippets, ...context }));
} else if (command === "read" && value) {
  console.log(JSON.stringify(readPage(active, value)));
} else {
  console.error("Use search 'TOPIC' [all] or read ID");
  process.exitCode = 1;
}
