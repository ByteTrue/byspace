/* eslint-disable complexity, max-depth -- Pure-Node TypeScript/schema parser; its branches mirror the source grammar. */
// Pure-Node TypeScript schema discovery for the protocol parity audits.
//
// `go-parity-audit.mjs` and `go-emit-parity.mjs` used to read only
// `web/src/protocol/messages.ts` and match one exact `z.object({` spelling. That silently
// skipped imported, re-exported, non-exported, chained, and factory-built schemas. This module
// keeps the audits dependency-free (the parity CI jobs run without `npm ci`) while resolving
// protocol submodules, imports/re-exports, object spreads, and `schemaRef` payloads.

import fs from "node:fs";
import path from "node:path";

const SOURCE_EXTENSIONS = [".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"];
const EMITTED_TO_SOURCE = {
  ".js": [".ts", ".tsx", ".js", ".jsx"],
  ".jsx": [".tsx", ".jsx"],
  ".mjs": [".mts", ".mjs"],
  ".cjs": [".cts", ".cjs"],
};

function normalizeFile(file) {
  return file.replaceAll("\\", "/");
}

export function isProtocolModuleFile(file) {
  const normalized = normalizeFile(file);
  return (
    /\.(?:ts|tsx|mts|cts|js|jsx|mjs|cjs)$/.test(normalized) &&
    !/\.(?:test|spec)\./.test(normalized) &&
    !normalized.includes("/generated/") &&
    !normalized.includes("/codegen/") &&
    !normalized.includes("/validation/")
  );
}

export function listProtocolFiles(root) {
  const protocolRoot = path.join(root, "web/src/protocol");
  const out = [];
  const walk = (dir) => {
    if (!fs.existsSync(dir)) return;
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) {
        if (["generated", "codegen", "validation", "node_modules"].includes(entry.name)) continue;
        walk(full);
      } else if (isProtocolModuleFile(full)) {
        out.push(normalizeFile(path.relative(root, full)));
      }
    }
  };
  walk(protocolRoot);
  return out.sort();
}

// ---------------------------------------------------------------------------------------------
// Tokenizer and tiny expression parser
// ---------------------------------------------------------------------------------------------

function decodeString(raw) {
  let out = "";
  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i];
    if (ch !== "\\") {
      out += ch;
      continue;
    }
    const next = raw[++i];
    if (next === undefined) break;
    if (next === "n") out += "\n";
    else if (next === "r") out += "\r";
    else if (next === "t") out += "\t";
    else if (next === "b") out += "\b";
    else if (next === "f") out += "\f";
    else if (next === "v") out += "\v";
    else if (next === "0") out += "\0";
    else if (next === "\n") continue;
    else out += next;
  }
  return out;
}

const REGEX_PREFIX_PUNCT = new Set([
  "(",
  "[",
  "{",
  ",",
  ":",
  ";",
  "=",
  "=>",
  "!",
  "?",
  "&&",
  "||",
  "??",
  "+",
  "-",
  "*",
  "/",
  "%",
]);
const REGEX_PREFIX_WORDS = new Set([
  "return",
  "case",
  "throw",
  "typeof",
  "void",
  "delete",
  "in",
  "of",
  "yield",
  "await",
]);

function tokenize(source) {
  const tokens = [];
  let i = 0;
  const n = source.length;
  const regexAllowed = () => {
    const prev = tokens[tokens.length - 1];
    if (!prev) return true;
    if (prev.type === "punct") return REGEX_PREFIX_PUNCT.has(prev.value);
    if (prev.type === "id") return REGEX_PREFIX_WORDS.has(prev.value);
    return false;
  };
  while (i < n) {
    const ch = source[i];
    if (/\s/.test(ch)) {
      i++;
      continue;
    }
    if (ch === "/" && source[i + 1] === "/") {
      while (i < n && source[i] !== "\n") i++;
      continue;
    }
    if (ch === "/" && source[i + 1] === "*") {
      i += 2;
      while (i < n && !(source[i] === "*" && source[i + 1] === "/")) i++;
      i += 2;
      continue;
    }
    if (ch === '"' || ch === "'") {
      const quote = ch;
      i++;
      const start = i;
      while (i < n && source[i] !== quote) {
        if (source[i] === "\\") i += 2;
        else i++;
      }
      tokens.push({ type: "string", value: decodeString(source.slice(start, i)) });
      i++;
      continue;
    }
    if (ch === "`") {
      // Template literals are rare in protocol module declarations; keep the raw body as a string.
      i++;
      const start = i;
      let depth = 0;
      while (i < n) {
        if (source[i] === "\\") {
          i += 2;
          continue;
        }
        if (source[i] === "$" && source[i + 1] === "{") {
          depth++;
          i += 2;
          continue;
        }
        if (source[i] === "}" && depth > 0) {
          depth--;
          i++;
          continue;
        }
        if (source[i] === "`" && depth === 0) break;
        i++;
      }
      tokens.push({ type: "string", value: decodeString(source.slice(start, i)) });
      i++;
      continue;
    }
    if (ch === "/" && regexAllowed()) {
      i++;
      const start = i;
      let inClass = false;
      while (i < n) {
        const c = source[i];
        if (c === "\\") {
          i += 2;
          continue;
        }
        if (c === "[") inClass = true;
        else if (c === "]") inClass = false;
        else if (c === "/" && !inClass) break;
        i++;
      }
      tokens.push({ type: "regex", value: source.slice(start, i) });
      i++;
      while (i < n && /[a-z]/i.test(source[i])) i++;
      continue;
    }
    if (/[A-Za-z_$]/.test(ch)) {
      const start = i;
      i++;
      while (i < n && /[A-Za-z0-9_$]/.test(source[i])) i++;
      tokens.push({ type: "id", value: source.slice(start, i) });
      continue;
    }
    if (/[0-9]/.test(ch)) {
      const start = i;
      i++;
      while (i < n && /[0-9a-fA-FxXoObB._]/.test(source[i])) i++;
      tokens.push({ type: "number", value: source.slice(start, i) });
      continue;
    }
    const three = source.slice(i, i + 3);
    if (["...", "===", "!==", ">>>"].includes(three)) {
      tokens.push({ type: "punct", value: three });
      i += 3;
      continue;
    }
    const two = source.slice(i, i + 2);
    if (["=>", "?.", "??", "&&", "||", "==", "!=", "<=", ">=", "++", "--"].includes(two)) {
      tokens.push({ type: "punct", value: two });
      i += 2;
      continue;
    }
    tokens.push({ type: "punct", value: ch });
    i++;
  }
  return tokens;
}

function isPunct(token, value) {
  return token && token.type === "punct" && token.value === value;
}

function isId(token, value) {
  return token && token.type === "id" && (value === undefined || token.value === value);
}

function matchBalanced(tokens, index, open, close) {
  let depth = 0;
  for (let i = index; i < tokens.length; i++) {
    const tok = tokens[i];
    if (isPunct(tok, open)) depth++;
    else if (isPunct(tok, close)) {
      depth--;
      if (depth === 0) return i + 1;
    }
  }
  return tokens.length;
}

function skipToBoundary(tokens, index) {
  let depth = 0;
  let i = index;
  while (i < tokens.length) {
    const tok = tokens[i];
    if (tok.type === "punct") {
      if (["(", "[", "{"].includes(tok.value)) depth++;
      else if ([")", "]", "}"].includes(tok.value)) {
        if (depth === 0) break;
        depth--;
      } else if (depth === 0 && [",", ";"].includes(tok.value)) break;
    }
    i++;
  }
  return i;
}

function skipTypeExpression(tokens, index) {
  let paren = 0;
  let bracket = 0;
  let brace = 0;
  let angle = 0;
  let i = index;
  while (i < tokens.length) {
    const tok = tokens[i];
    if (tok.type === "punct") {
      const v = tok.value;
      if (v === "(") paren++;
      else if (v === ")") {
        if (paren === 0 && bracket === 0 && brace === 0 && angle === 0) break;
        paren = Math.max(0, paren - 1);
      } else if (v === "[") bracket++;
      else if (v === "]") {
        if (paren === 0 && bracket === 0 && brace === 0 && angle === 0) break;
        bracket = Math.max(0, bracket - 1);
      } else if (v === "{") brace++;
      else if (v === "}") {
        if (paren === 0 && bracket === 0 && brace === 0 && angle === 0) break;
        brace = Math.max(0, brace - 1);
      } else if (v === "<") angle++;
      else if (v === ">") angle = Math.max(0, angle - 1);
      else if (
        [",", ";"].includes(v) &&
        paren === 0 &&
        bracket === 0 &&
        brace === 0 &&
        angle === 0
      ) {
        break;
      }
    }
    i++;
  }
  return i;
}

function parseExpression(tokens, start) {
  const { node, next } = parseUnaryPostfix(tokens, start);
  if (next < tokens.length) {
    const tok = tokens[next];
    if (
      (tok.type === "punct" &&
        [
          "?",
          ":",
          "+",
          "-",
          "*",
          "/",
          "%",
          "&&",
          "||",
          "??",
          "==",
          "!=",
          "===",
          "!==",
          "<=",
          ">=",
          "=",
          "+=",
          "-=",
        ].includes(tok.value)) ||
      (tok.type === "punct" && tok.value === "<") ||
      (tok.type === "punct" && tok.value === ">")
    ) {
      return { node: { kind: "unknown" }, next: skipToBoundary(tokens, next) };
    }
  }
  return { node, next };
}

function parseUnaryPostfix(tokens, start) {
  let i = start;
  while (
    isPunct(tokens[i], "!") ||
    isPunct(tokens[i], "-") ||
    isPunct(tokens[i], "+") ||
    isPunct(tokens[i], "~") ||
    isId(tokens[i], "typeof") ||
    isId(tokens[i], "void") ||
    isId(tokens[i], "await")
  ) {
    i++;
  }
  if (isId(tokens[i], "new")) {
    // `new Set(...)` etc is not a schema declaration; consume the constructor chain.
    i++;
    const r = parseUnaryPostfix(tokens, i);
    return { node: { kind: "unknown" }, next: skipToBoundary(tokens, r.next) };
  }
  let { node, next } = parsePrimary(tokens, i);
  while (next < tokens.length) {
    const tok = tokens[next];
    if ((isPunct(tok, ".") || isPunct(tok, "?.")) && isId(tokens[next + 1])) {
      node = { kind: "member", object: node, property: tokens[next + 1].value };
      next += 2;
      continue;
    }
    if (isPunct(tok, "[")) {
      const close = matchBalanced(tokens, next, "[", "]");
      let inner = { kind: "unknown" };
      if (next + 1 < close - 1) inner = parseExpression(tokens, next + 1).node;
      node = { kind: "index", object: node, index: inner };
      next = close;
      continue;
    }
    if (isPunct(tok, "(")) {
      const close = matchBalanced(tokens, next, "(", ")");
      const args = [];
      let j = next + 1;
      while (j < close - 1) {
        if (isPunct(tokens[j], ",")) {
          j++;
          continue;
        }
        const arg = parseExpression(tokens, j);
        args.push(arg.node);
        if (arg.next <= j) j++;
        else j = arg.next;
        while (j < close - 1 && !isPunct(tokens[j], ",")) j++;
      }
      node = { kind: "call", callee: node, args };
      next = close;
      continue;
    }
    if (isId(tok, "as") || isId(tok, "satisfies")) {
      next = skipTypeExpression(tokens, next + 1);
      continue;
    }
    if (isPunct(tok, "!")) {
      next++;
      continue;
    }
    break;
  }
  return { node, next };
}

function parsePrimary(tokens, start) {
  const tok = tokens[start];
  if (!tok) return { node: { kind: "unknown" }, next: start };
  if (tok.type === "string")
    return { node: { kind: "literal", value: tok.value }, next: start + 1 };
  if (tok.type === "number") {
    return { node: { kind: "literal", value: Number(tok.value) }, next: start + 1 };
  }
  if (tok.type === "regex") return { node: { kind: "unknown" }, next: start + 1 };
  if (tok.type === "id") {
    if (tok.value === "true") return { node: { kind: "literal", value: true }, next: start + 1 };
    if (tok.value === "false") return { node: { kind: "literal", value: false }, next: start + 1 };
    if (tok.value === "null") return { node: { kind: "literal", value: null }, next: start + 1 };
    if (tok.value === "undefined") {
      return { node: { kind: "literal", value: undefined }, next: start + 1 };
    }
    if (tok.value === "function") {
      return { node: { kind: "unknown" }, next: skipFunctionExpression(tokens, start) };
    }
    return { node: { kind: "id", name: tok.value }, next: start + 1 };
  }
  if (isPunct(tok, "(")) {
    const close = matchBalanced(tokens, start, "(", ")");
    const after = tokens[close];
    if (isPunct(after, "=>")) {
      const bodyStart = close + 1;
      if (isPunct(tokens[bodyStart], "{")) {
        return {
          node: { kind: "arrow", body: { kind: "skip" } },
          next: matchBalanced(tokens, bodyStart, "{", "}"),
        };
      }
      // Only parse simple arrow bodies (`() => SomeSchema`); skip complex expressions in callbacks.
      const bodyEnd = skipToBoundary(tokens, bodyStart);
      const complex = tokens
        .slice(bodyStart, bodyEnd)
        .some(
          (t) =>
            (t.type === "punct" && ["?", "===", "!==", "&&", "||", "??"].includes(t.value)) ||
            (t.type === "id" && ["if", "return", "function"].includes(t.value)),
        );
      if (complex) {
        return { node: { kind: "arrow", body: { kind: "skip" } }, next: bodyEnd };
      }
      const body = parseExpression(tokens, bodyStart);
      return { node: { kind: "arrow", body: body.node }, next: Math.min(body.next, bodyEnd) };
    }
    const inner = parseExpression(tokens, start + 1);
    return { node: inner.node, next: close };
  }
  if (isPunct(tok, "[")) {
    const close = matchBalanced(tokens, start, "[", "]");
    const items = [];
    let j = start + 1;
    while (j < close - 1) {
      if (isPunct(tokens[j], ",")) {
        j++;
        continue;
      }
      if (isPunct(tokens[j], "...")) {
        const spread = parseExpression(tokens, j + 1);
        items.push({ kind: "spread", value: spread.node });
        j = Math.max(spread.next, j + 1);
      } else {
        const item = parseExpression(tokens, j);
        items.push(item.node);
        j = Math.max(item.next, j + 1);
      }
      while (j < close - 1 && !isPunct(tokens[j], ",")) j++;
    }
    return { node: { kind: "array", items }, next: close };
  }
  if (isPunct(tok, "{")) {
    const close = matchBalanced(tokens, start, "{", "}");
    return { node: parseObjectLiteral(tokens, start, close), next: close };
  }
  return { node: { kind: "unknown" }, next: start + 1 };
}

function skipFunctionExpression(tokens, start) {
  let i = start + 1;
  if (isPunct(tokens[i], "*")) i++;
  if (isId(tokens[i])) i++;
  if (isPunct(tokens[i], "<")) i = matchBalanced(tokens, i, "<", ">");
  if (isPunct(tokens[i], "(")) i = matchBalanced(tokens, i, "(", ")");
  if (isPunct(tokens[i], ":")) i = skipTypeExpression(tokens, i + 1);
  if (isPunct(tokens[i], "{")) i = matchBalanced(tokens, i, "{", "}");
  return i;
}

function parseObjectLiteral(tokens, open, close) {
  const props = [];
  let i = open + 1;
  while (i < close - 1) {
    if (isPunct(tokens[i], ",")) {
      i++;
      continue;
    }
    if (isPunct(tokens[i], "...")) {
      const spread = parseExpression(tokens, i + 1);
      props.push({ spread: true, value: spread.node });
      i = Math.max(spread.next, i + 1);
      while (i < close - 1 && !isPunct(tokens[i], ",")) i++;
      continue;
    }
    let key = null;
    if (
      tokens[i] &&
      (tokens[i].type === "id" || tokens[i].type === "string" || tokens[i].type === "number")
    ) {
      key = tokens[i].value;
      i++;
    } else {
      // Computed or malformed property: skip to the next comma.
      while (i < close - 1 && !isPunct(tokens[i], ",")) i++;
      continue;
    }
    if (isPunct(tokens[i], ":")) {
      i++;
      const value = parseExpression(tokens, i);
      props.push({ key: String(key), value: value.node });
      i = Math.max(value.next, i + 1);
      while (i < close - 1 && !isPunct(tokens[i], ",")) i++;
    } else if (isPunct(tokens[i], "(")) {
      // Method shorthand in an object constant: skip its body.
      i = matchBalanced(tokens, i, "(", ")");
      if (isPunct(tokens[i], ":")) i = skipTypeExpression(tokens, i + 1);
      if (isPunct(tokens[i], "{")) i = matchBalanced(tokens, i, "{", "}");
      while (i < close - 1 && !isPunct(tokens[i], ",")) i++;
    } else {
      props.push({ key: String(key), value: { kind: "id", name: String(key) } });
      while (i < close - 1 && !isPunct(tokens[i], ",")) i++;
    }
  }
  return { kind: "object", props };
}

// ---------------------------------------------------------------------------------------------
// Module discovery: imports, re-exports, declarations, factory functions
// ---------------------------------------------------------------------------------------------

function skipStatement(tokens, start) {
  let i = start;
  let paren = 0;
  let bracket = 0;
  let brace = 0;
  while (i < tokens.length) {
    const tok = tokens[i];
    if (tok.type === "punct") {
      if (tok.value === "(") paren++;
      else if (tok.value === ")" && paren > 0) paren--;
      else if (tok.value === "[") bracket++;
      else if (tok.value === "]" && bracket > 0) bracket--;
      else if (tok.value === "{") brace++;
      else if (tok.value === "}" && brace > 0) brace--;
      else if (tok.value === ";" && paren === 0 && bracket === 0 && brace === 0) {
        return i + 1;
      }
    }
    if (brace === 0 && paren === 0 && bracket === 0 && tok.type === "id" && i > start) {
      if (
        [
          "const",
          "let",
          "var",
          "function",
          "class",
          "interface",
          "type",
          "export",
          "import",
        ].includes(tok.value)
      ) {
        return i;
      }
    }
    i++;
  }
  return i;
}

function parseImportStatement(tokens, start, mod) {
  let i = start + 1;
  const typeOnly = isId(tokens[i], "type");
  if (typeOnly) i++;
  if (isPunct(tokens[i], "{")) {
    const close = matchBalanced(tokens, i, "{", "}");
    const specs = [];
    let j = i + 1;
    while (j < close - 1) {
      if (isPunct(tokens[j], ",")) {
        j++;
        continue;
      }
      let specTypeOnly = typeOnly;
      if (isId(tokens[j], "type")) {
        specTypeOnly = true;
        j++;
      }
      if (!isId(tokens[j])) {
        while (j < close - 1 && !isPunct(tokens[j], ",")) j++;
        continue;
      }
      const importedName = tokens[j].value;
      j++;
      let localName = importedName;
      if (isId(tokens[j], "as") && isId(tokens[j + 1])) {
        localName = tokens[j + 1].value;
        j += 2;
      }
      specs.push({ importedName, localName, typeOnly: specTypeOnly });
      while (j < close - 1 && !isPunct(tokens[j], ",")) j++;
    }
    i = close;
    if (isId(tokens[i], "from")) {
      const specTok = tokens[i + 1];
      if (specTok && specTok.type === "string") {
        mod.specifiers.push(specTok.value);
        for (const spec of specs) {
          if (spec.typeOnly) continue;
          mod.imports.set(spec.localName, {
            specifier: specTok.value,
            importedName: spec.importedName,
          });
        }
        i += 2;
      }
    }
  } else if (tokens[i] && tokens[i].type === "string") {
    mod.specifiers.push(tokens[i].value);
    i++;
  } else {
    // Default / namespace import: keep the edge for the graph, skip the binding.
    let end = i;
    while (end < tokens.length && !isPunct(tokens[end], ";")) {
      if (isId(tokens[end], "from") && tokens[end + 1]?.type === "string") {
        mod.specifiers.push(tokens[end + 1].value);
        end += 2;
        break;
      }
      end++;
    }
    i = end;
  }
  while (i < tokens.length && !isPunct(tokens[i], ";")) i++;
  return isPunct(tokens[i], ";") ? i + 1 : i;
}

function splitSpecifierList(tokens, open, close) {
  const entries = [];
  let start = open + 1;
  let depth = 0;
  for (let i = open + 1; i < close - 1; i++) {
    const tok = tokens[i];
    if (tok && tok.type === "punct" && ["(", "[", "{"].includes(tok.value)) depth++;
    else if (tok && tok.type === "punct" && [")", "]", "}"].includes(tok.value)) depth--;
    if (isPunct(tok, ",") && depth === 0) {
      if (i > start) entries.push(tokens.slice(start, i));
      start = i + 1;
    }
  }
  if (start < close - 1) entries.push(tokens.slice(start, close - 1));
  return entries;
}

function parseExportStatement(tokens, start, mod) {
  let i = start + 1;
  if (isId(tokens[i], "type")) {
    // Type-only exports carry no schema value, but keep `from` edges for the module graph.
    let j = i + 1;
    while (j < tokens.length && !isPunct(tokens[j], ";")) {
      if (isId(tokens[j], "from") && tokens[j + 1]?.type === "string") {
        mod.specifiers.push(tokens[j + 1].value);
      }
      j++;
    }
    return j < tokens.length ? j + 1 : j;
  }
  if (isPunct(tokens[i], "*")) {
    let j = i + 1;
    while (j < tokens.length && !isId(tokens[j], "from") && !isPunct(tokens[j], ";")) j++;
    if (isId(tokens[j], "from") && tokens[j + 1]?.type === "string") {
      mod.wildcardExports.push(tokens[j + 1].value);
      mod.specifiers.push(tokens[j + 1].value);
      j += 2;
    }
    while (j < tokens.length && !isPunct(tokens[j], ";")) j++;
    return isPunct(tokens[j], ";") ? j + 1 : j;
  }
  if (isPunct(tokens[i], "{")) {
    const close = matchBalanced(tokens, i, "{", "}");
    const entries = splitSpecifierList(tokens, i, close);
    let j = close;
    let fromSpec = null;
    if (isId(tokens[j], "from") && tokens[j + 1]?.type === "string") {
      fromSpec = tokens[j + 1].value;
      mod.specifiers.push(fromSpec);
      j += 2;
    }
    for (const entry of entries) {
      let k = 0;
      if (isId(entry[k], "type")) continue;
      if (!isId(entry[k])) continue;
      const importedName = entry[k].value;
      let exportedName = importedName;
      if (isId(entry[k + 1], "as") && isId(entry[k + 2])) exportedName = entry[k + 2].value;
      if (fromSpec) {
        mod.reExports.push({ exportedName, importedName, specifier: fromSpec });
      } else {
        mod.localExports.set(exportedName, importedName);
      }
    }
    while (j < tokens.length && !isPunct(tokens[j], ";")) j++;
    return isPunct(tokens[j], ";") ? j + 1 : j;
  }
  if (isId(tokens[i], "const") || isId(tokens[i], "let") || isId(tokens[i], "var")) {
    return parseVariableStatement(tokens, i, mod, true);
  }
  if (isId(tokens[i], "async") && isId(tokens[i + 1], "function")) i++;
  if (isId(tokens[i], "function")) {
    return parseFunctionDeclaration(tokens, i, mod, true);
  }
  return skipStatement(tokens, start);
}

function findAssignment(tokens, start) {
  let paren = 0;
  let bracket = 0;
  let brace = 0;
  let angle = 0;
  for (let i = start; i < tokens.length; i++) {
    const tok = tokens[i];
    if (tok.type !== "punct") continue;
    const v = tok.value;
    if (v === "(") paren++;
    else if (v === ")") paren = Math.max(0, paren - 1);
    else if (v === "[") bracket++;
    else if (v === "]") bracket = Math.max(0, bracket - 1);
    else if (v === "{") brace++;
    else if (v === "}") brace = Math.max(0, brace - 1);
    else if (v === "<") angle++;
    else if (v === ">") angle = Math.max(0, angle - 1);
    else if (v === "=" && paren === 0 && bracket === 0 && brace === 0 && angle === 0) return i;
    else if (v === ";" && paren === 0 && bracket === 0 && brace === 0 && angle === 0) return -1;
  }
  return -1;
}

function parseVariableStatement(tokens, start, mod, exported) {
  let i = start + 1;
  while (i < tokens.length) {
    if (!isId(tokens[i])) break;
    const name = tokens[i].value;
    i++;
    if (isPunct(tokens[i], "!")) i++;
    const assign = findAssignment(tokens, i);
    if (assign === -1) break;
    const exprStart = assign + 1;
    const expr = parseExpression(tokens, exprStart);
    mod.declarations.set(name, { kind: "const", init: expr.node });
    if (exported) mod.localExports.set(name, name);
    i = expr.next;
    while (i < tokens.length && !isPunct(tokens[i], ",") && !isPunct(tokens[i], ";")) {
      // Resynchronize after an expression that stopped on a token our parser skipped.
      if (isPunct(tokens[i], ",") || isPunct(tokens[i], ";")) break;
      i = skipToBoundary(tokens, i);
      if (i <= expr.next) i = expr.next + 1;
    }
    if (isPunct(tokens[i], ",")) {
      i++;
      continue;
    }
    if (isPunct(tokens[i], ";")) i++;
    break;
  }
  return i;
}

function parseFunctionDeclaration(tokens, start, mod, exported) {
  let i = start + 1;
  if (isPunct(tokens[i], "*")) i++;
  if (!isId(tokens[i])) return skipStatement(tokens, start);
  const name = tokens[i].value;
  i++;
  if (isPunct(tokens[i], "<")) i = matchBalanced(tokens, i, "<", ">");
  const params = [];
  if (isPunct(tokens[i], "(")) {
    const close = matchBalanced(tokens, i, "(", ")");
    for (const entry of splitSpecifierList(tokens, i, close)) {
      let k = 0;
      if (isPunct(entry[k], "...")) k++;
      if (isId(entry[k])) params.push(entry[k].value);
    }
    i = close;
  }
  if (isPunct(tokens[i], ":")) {
    if (isPunct(tokens[i + 1], "{")) {
      const typeEnd = matchBalanced(tokens, i + 1, "{", "}");
      if (isPunct(tokens[typeEnd], "{")) i = typeEnd;
      else i = typeEnd;
    } else {
      let paren = 0;
      let bracket = 0;
      let angle = 0;
      i++;
      while (i < tokens.length) {
        const tok = tokens[i];
        if (tok.type === "punct") {
          if (tok.value === "(") paren++;
          else if (tok.value === ")") paren = Math.max(0, paren - 1);
          else if (tok.value === "[") bracket++;
          else if (tok.value === "]") bracket = Math.max(0, bracket - 1);
          else if (tok.value === "<") angle++;
          else if (tok.value === ">") angle = Math.max(0, angle - 1);
          else if (tok.value === "{" && paren === 0 && bracket === 0 && angle === 0) break;
        }
        i++;
      }
    }
  }
  if (!isPunct(tokens[i], "{")) {
    mod.declarations.set(name, { kind: "function", params, returnNode: { kind: "unknown" } });
    if (exported) mod.localExports.set(name, name);
    return skipStatement(tokens, start);
  }
  const bodyStart = i;
  const bodyEnd = matchBalanced(tokens, bodyStart, "{", "}");
  let returnNode = { kind: "unknown" };
  let depth = 0;
  for (let j = bodyStart + 1; j < bodyEnd - 1; j++) {
    const tok = tokens[j];
    if (tok.type === "punct") {
      if (["(", "[", "{"].includes(tok.value)) depth++;
      else if ([")", "]", "}"].includes(tok.value)) depth = Math.max(0, depth - 1);
    }
    if (depth === 0 && isId(tok, "return")) {
      if (isPunct(tokens[j + 1], ";") || j + 1 >= bodyEnd - 1) {
        returnNode = { kind: "literal", value: undefined };
      } else {
        returnNode = parseExpression(tokens, j + 1).node;
      }
      break;
    }
  }
  mod.declarations.set(name, { kind: "function", params, returnNode });
  if (exported) mod.localExports.set(name, name);
  return bodyEnd;
}

function parseModule(source) {
  const tokens = tokenize(source);
  const mod = {
    imports: new Map(),
    reExports: [],
    wildcardExports: [],
    localExports: new Map(),
    declarations: new Map(),
    specifiers: [],
  };
  let i = 0;
  while (i < tokens.length) {
    const tok = tokens[i];
    if (isId(tok, "import")) {
      i = parseImportStatement(tokens, i, mod);
      continue;
    }
    if (isId(tok, "export")) {
      i = parseExportStatement(tokens, i, mod);
      continue;
    }
    if (isId(tok, "const") || isId(tok, "let") || isId(tok, "var")) {
      i = parseVariableStatement(tokens, i, mod, false);
      continue;
    }
    if (isId(tok, "async") && isId(tokens[i + 1], "function")) {
      i = parseFunctionDeclaration(tokens, i + 1, mod, false);
      continue;
    }
    if (isId(tok, "function")) {
      i = parseFunctionDeclaration(tokens, i, mod, false);
      continue;
    }
    if (
      isId(tok, "type") ||
      isId(tok, "interface") ||
      isId(tok, "declare") ||
      isId(tok, "enum") ||
      isId(tok, "namespace") ||
      isId(tok, "class")
    ) {
      i = skipStatement(tokens, i);
      continue;
    }
    i++;
  }
  return mod;
}

// ---------------------------------------------------------------------------------------------
// Program: module resolution + schema evaluation
// ---------------------------------------------------------------------------------------------

function resolveSpecifier(fromFile, specifier, fileSet) {
  if (typeof specifier !== "string") return null;
  let base = null;
  if (specifier.startsWith("@/")) {
    base = path.posix.normalize(`web/src/${specifier.slice(2)}`);
  } else if (specifier.startsWith("./") || specifier.startsWith("../")) {
    base = path.posix.normalize(path.posix.join(path.posix.dirname(fromFile), specifier));
  } else if (specifier.startsWith("web/")) {
    base = path.posix.normalize(specifier);
  }
  if (!base) return null;
  const attempts = [base];
  const ext = path.posix.extname(base).toLowerCase();
  const replacements = EMITTED_TO_SOURCE[ext];
  if (replacements) {
    const stem = base.slice(0, -ext.length);
    for (const replacement of replacements) attempts.push(stem + replacement);
    attempts.push(stem);
  }
  for (const sourceExt of SOURCE_EXTENSIONS) attempts.push(base + sourceExt);
  for (const sourceExt of SOURCE_EXTENSIONS) attempts.push(`${base}/index${sourceExt}`);
  return attempts.find((candidate) => fileSet.has(candidate)) ?? null;
}

export function createProtocolProgram(fileSources) {
  const sources = new Map();
  for (const [file, source] of fileSources) sources.set(normalizeFile(file), source);
  const files = [...sources.keys()].sort();
  const fileSet = new Set(files);
  const modules = new Map();
  for (const file of files) {
    modules.set(file, { file, ...parseModule(sources.get(file)) });
  }
  for (const mod of modules.values()) {
    mod.importTargets = new Map();
    for (const [localName, binding] of mod.imports) {
      const target = resolveSpecifier(mod.file, binding.specifier, fileSet);
      if (target) mod.importTargets.set(localName, { ...binding, file: target });
    }
  }
  for (const mod of modules.values()) {
    mod.reExportTargets = mod.reExports
      .map((entry) => ({
        ...entry,
        file: resolveSpecifier(mod.file, entry.specifier, fileSet),
      }))
      .filter((entry) => entry.file);
    mod.wildcardTargets = mod.wildcardExports
      .map((specifier) => resolveSpecifier(mod.file, specifier, fileSet))
      .filter(Boolean);
  }

  const declarationCache = new Map();

  function lookupExport(mod, name, visited = new Set()) {
    if (!mod) return null;
    const key = `${mod.file}#${name}`;
    if (visited.has(key)) return null;
    visited.add(key);
    if (mod.declarations.has(name)) return { mod, name };
    const localName = mod.localExports.get(name);
    if (localName) {
      if (mod.declarations.has(localName)) return { mod, name: localName };
      const imported = lookupImport(mod, localName, visited);
      if (imported) return imported;
    }
    for (const entry of mod.reExportTargets) {
      if (entry.exportedName === name) {
        const target = modules.get(entry.file);
        const resolved = lookupExport(target, entry.importedName, visited);
        if (resolved) return resolved;
      }
    }
    for (const targetFile of mod.wildcardTargets) {
      const resolved = lookupExport(modules.get(targetFile), name, visited);
      if (resolved) return resolved;
    }
    return null;
  }

  function lookupImport(mod, localName, visited = new Set()) {
    const binding = mod.importTargets.get(localName);
    if (!binding) return null;
    return lookupExport(modules.get(binding.file), binding.importedName, visited);
  }

  function resolveBinding(mod, name, visited = new Set()) {
    if (mod.declarations.has(name)) return { mod, name };
    const key = `${mod.file}#local:${name}`;
    if (visited.has(key)) return null;
    visited.add(key);
    if (mod.importTargets.has(name)) return lookupImport(mod, name, visited);
    if (mod.localExports.has(name)) {
      const localName = mod.localExports.get(name);
      if (mod.declarations.has(localName)) return { mod, name: localName };
      return lookupImport(mod, localName, visited);
    }
    return null;
  }

  function resolveRef(mod, name, seen = new Set()) {
    const binding = resolveBinding(mod, name, new Set());
    if (!binding) return null;
    // Follow aliases (const X = Y) until a non-alias declaration is found.
    const key = `${binding.mod.file}#${binding.name}`;
    if (seen.has(key)) return null;
    seen.add(key);
    const decl = binding.mod.declarations.get(binding.name);
    if (!decl) return null;
    return { mod: binding.mod, name: binding.name, decl };
  }

  function evalDeclaration(mod, name, env = new Map(), seen = new Set()) {
    const key = `${mod.file}#${name}#${envKey(env)}`;
    if (!env.size && declarationCache.has(key)) return declarationCache.get(key);
    if (seen.has(key)) return { kind: "unknown" };
    const nextSeen = new Set(seen);
    nextSeen.add(key);
    const decl = mod.declarations.get(name);
    if (!decl) return { kind: "unknown" };
    let result;
    if (decl.kind === "const") {
      result = evalNode(mod, decl.init, env, nextSeen);
    } else {
      result = { kind: "functionRef", decl, mod };
    }
    if (!env.size) declarationCache.set(key, result);
    return result;
  }

  function envKey(env) {
    if (!env.size) return "";
    return [...env.entries()]
      .map(([key, value]) => `${key}:${value.kind}:${String(value.value ?? value.name ?? "")}`)
      .sort()
      .join(",");
  }

  function cloneNode(node, patch = {}) {
    return {
      ...node,
      ...patch,
      optional: patch.optional ?? node.optional,
      nullable: patch.nullable ?? node.nullable,
    };
  }

  function resolveNode(node, seen = new Set()) {
    if (!node) return { kind: "unknown" };
    if (node.kind === "ref") {
      const key = `${node.mod.file}#${node.name}`;
      if (seen.has(key)) return cloneNode({ kind: "unknown" }, node);
      const binding = resolveRef(node.mod, node.name, new Set());
      if (!binding) return cloneNode({ kind: "unknown" }, node);
      const nextSeen = new Set(seen);
      nextSeen.add(key);
      const resolved = evalDeclaration(binding.mod, binding.name, new Map(), nextSeen);
      return cloneNode(resolved, {
        kind: resolved.kind,
        optional: node.optional || resolved.optional,
        nullable: node.nullable || resolved.nullable,
        hasDefault: node.hasDefault || resolved.hasDefault,
      });
    }
    return node;
  }

  function literalValue(node, mod, env, seen = new Set()) {
    const resolved = node.kind === "ref" ? resolveNode(node, seen) : node;
    if (!resolved) return undefined;
    if (resolved.kind === "literal") return resolved.value;
    if (resolved.kind === "enumValue") return resolved.values;
    if (resolved.kind === "array") return arrayValues(resolved, mod, env, seen);
    if (resolved.kind === "object") return resolved;
    return undefined;
  }

  function arrayValues(node, mod, env, seen) {
    const values = [];
    for (const item of node.items) {
      if (item.kind === "spread") {
        const spread = resolveNode(item.value, seen);
        if (spread.kind === "array") {
          const nested = arrayValues(spread, mod, env, seen);
          if (nested) values.push(...nested);
        }
        continue;
      }
      const value = literalValue(item, mod, env, seen);
      if (Array.isArray(value)) values.push(...value);
      else if (value !== undefined) values.push(value);
    }
    return values;
  }

  function evalObjectLiteral(node, mod, env, seen) {
    const fields = [];
    for (const prop of node.props) {
      if (prop.spread) {
        const resolved = resolveNode(evalNode(mod, prop.value, env, seen), seen);
        if (resolved.kind === "object") {
          for (const field of resolved.fields) fields.push(field);
        }
        continue;
      }
      const value = evalNode(mod, prop.value, env, seen);
      fields.push({ name: prop.key, schema: value });
    }
    return { kind: "object", fields };
  }

  function evalZodCall(property, args, mod, env, seen) {
    const evalArg = (index) => (args[index] ? evalNode(mod, args[index], env, seen) : null);
    if (property === "object") {
      const arg = args[0];
      if (arg && arg.kind === "object") return evalObjectLiteral(arg, mod, env, seen);
      return { kind: "object", fields: [] };
    }
    if (property === "discriminatedUnion" || property === "union") {
      const arrayArg = property === "discriminatedUnion" ? args[1] : args[0];
      const variants = [];
      if (arrayArg && arrayArg.kind === "array") {
        for (const item of arrayArg.items) {
          const resolved = resolveNode(evalNode(mod, item, env, seen), seen);
          if (resolved.kind !== "unknown") variants.push(resolved);
        }
      }
      return { kind: "union", variants };
    }
    if (property === "intersection") {
      const left = evalArg(0);
      const right = evalArg(1);
      return { kind: "intersection", left, right };
    }
    if (property === "array") {
      return { kind: "array", item: evalArg(0) };
    }
    if (property === "enum") {
      const arg = args[0];
      const resolved = arg ? resolveNode(evalNode(mod, arg, env, seen), seen) : null;
      let values = [];
      if (resolved && resolved.kind === "array") values = arrayValues(resolved, mod, env, seen);
      else if (resolved && resolved.kind === "enum") values = resolved.values;
      return { kind: "enum", values: values.filter((v) => typeof v === "string") };
    }
    if (property === "literal") {
      const arg = args[0];
      const value = arg ? literalValue(evalNode(mod, arg, env, seen), mod, env, seen) : undefined;
      return { kind: "literal", value };
    }
    if (property === "preprocess") {
      return evalArg(1) ?? { kind: "unknown" };
    }
    if (property === "lazy") {
      const arg = args[0];
      if (arg && arg.kind === "arrow") return evalNode(mod, arg.body, env, seen);
      return { kind: "unknown" };
    }
    if (property === "record") return { kind: "unknown" };
    if (
      ["string", "number", "boolean", "null", "any", "unknown", "json", "never"].includes(property)
    ) {
      return { kind: property };
    }
    return { kind: property };
  }

  function mergeFields(baseFields, extraFields, overwrite = true) {
    const out = [];
    const indexByName = new Map();
    for (const field of baseFields) {
      indexByName.set(field.name, out.length);
      out.push(field);
    }
    for (const field of extraFields) {
      if (overwrite && indexByName.has(field.name)) {
        out[indexByName.get(field.name)] = field;
      } else if (!indexByName.has(field.name)) {
        indexByName.set(field.name, out.length);
        out.push(field);
      }
    }
    return out;
  }

  function objectKeysFromArg(arg, mod, env, seen) {
    if (!arg || arg.kind !== "object") return [];
    return evalObjectLiteral(arg, mod, env, seen).fields.map((field) => field.name);
  }

  function applyMethod(receiver, method, args, mod, env, seen) {
    const resolveForShape = ["extend", "merge", "and", "omit", "pick", "partial"];
    const resolved = resolveForShape.includes(method) ? resolveNode(receiver, seen) : receiver;
    const argNode = args[0];
    if (method === "extend") {
      if (resolved.kind === "object" && argNode && argNode.kind === "object") {
        const extra = evalObjectLiteral(argNode, mod, env, seen);
        return cloneNode(resolved, { fields: mergeFields(resolved.fields, extra.fields) });
      }
      return resolved;
    }
    if (method === "merge" || method === "and") {
      const other = argNode ? resolveNode(evalNode(mod, argNode, env, seen), seen) : null;
      if (resolved.kind === "object" && other?.kind === "object") {
        return cloneNode(resolved, { fields: mergeFields(resolved.fields, other.fields) });
      }
      if (resolved.kind === "union" && other?.kind === "object") {
        return cloneNode(resolved, { extraFields: other.fields });
      }
      if (resolved.kind === "object" && other?.kind === "union") {
        return cloneNode(other, { extraFields: resolved.fields });
      }
      return resolved;
    }
    if (method === "omit") {
      if (resolved.kind !== "object") return resolved;
      const keys = new Set(objectKeysFromArg(argNode, mod, env, seen));
      return cloneNode(resolved, { fields: resolved.fields.filter((f) => !keys.has(f.name)) });
    }
    if (method === "pick") {
      if (resolved.kind !== "object") return resolved;
      const keys = new Set(objectKeysFromArg(argNode, mod, env, seen));
      return cloneNode(resolved, { fields: resolved.fields.filter((f) => keys.has(f.name)) });
    }
    if (method === "partial") {
      const keys =
        argNode && argNode.kind === "object"
          ? new Set(objectKeysFromArg(argNode, mod, env, seen))
          : null;
      if (resolved.kind !== "object") return cloneNode(resolved, { optional: true });
      return cloneNode(resolved, {
        fields: resolved.fields.map((field) =>
          !keys || keys.has(field.name)
            ? { ...field, schema: cloneNode(field.schema, { optional: true }) }
            : field,
        ),
      });
    }
    if (method === "optional") return cloneNode(resolved, { optional: true });
    if (method === "nullable") return cloneNode(resolved, { nullable: true });
    if (method === "nullish") return cloneNode(resolved, { optional: true, nullable: true });
    if (method === "default" || method === "prefault") {
      return cloneNode(resolved, { hasDefault: true });
    }
    if (method === "transform") {
      // TextAttachmentSchema etc keep their structural fields; callback is skipped.
      return resolved;
    }
    if (
      [
        "strict",
        "passthrough",
        "strip",
        "readonly",
        "catch",
        "refine",
        "superRefine",
        "describe",
        "meta",
        "brand",
        "check",
        "regex",
        "int",
        "positive",
        "nonnegative",
        "negative",
        "min",
        "max",
        "trim",
        "datetime",
        "length",
        "nonempty",
        "email",
        "url",
        "uuid",
        "finite",
        "safe",
        "multipleOf",
      ].includes(method)
    ) {
      return resolved;
    }
    return resolved;
  }

  function evalCall(node, mod, env, seen) {
    const callee = node.callee;
    if (callee.kind === "member" && callee.object.kind === "id" && callee.object.name === "z") {
      return evalZodCall(callee.property, node.args, mod, env, seen);
    }
    if (callee.kind === "member") {
      const receiver = evalNode(mod, callee.object, env, seen);
      return applyMethod(receiver, callee.property, node.args, mod, env, seen);
    }
    if (callee.kind === "id") {
      if (env.has(callee.name)) {
        const value = env.get(callee.name);
        if (value.kind === "functionRef") return callFunction(value, node.args, mod, env, seen);
        return value;
      }
      const binding = resolveBinding(mod, callee.name);
      if (binding) {
        const decl = binding.mod.declarations.get(binding.name);
        if (decl?.kind === "function") {
          return callFunction({ decl, mod: binding.mod }, node.args, mod, env, seen);
        }
        const value = evalDeclaration(binding.mod, binding.name, new Map(), seen);
        if (value.kind === "functionRef") return callFunction(value, node.args, mod, env, seen);
        return resolveNode(value, seen);
      }
      return { kind: "unknown" };
    }
    if (callee.kind === "call" || callee.kind === "id") {
      return { kind: "unknown" };
    }
    return { kind: "unknown" };
  }

  function callFunction(fn, args, callerMod, callerEnv, seen) {
    const callEnv = new Map();
    fn.decl.params.forEach((param, index) => {
      const arg = args[index];
      if (!arg) return;
      callEnv.set(param, evalNode(callerMod, arg, callerEnv, seen));
    });
    return resolveNode(evalNode(fn.mod, fn.decl.returnNode, callEnv, seen), seen);
  }

  function evalNode(mod, node, env = new Map(), seen = new Set()) {
    if (!node) return { kind: "unknown" };
    switch (node.kind) {
      case "literal":
        return { kind: "literal", value: node.value };
      case "id": {
        if (env.has(node.name)) return env.get(node.name);
        if (node.name === "true") return { kind: "literal", value: true };
        if (node.name === "false") return { kind: "literal", value: false };
        if (node.name === "null") return { kind: "literal", value: null };
        if (node.name === "undefined") return { kind: "literal", value: undefined };
        const binding = resolveBinding(mod, node.name);
        if (!binding) return { kind: "external", name: node.name };
        const decl = binding.mod.declarations.get(binding.name);
        if (decl?.kind === "function") return { kind: "functionRef", decl, mod: binding.mod };
        const key = `${binding.mod.file}#${binding.name}`;
        if (seen.has(key)) return { kind: "unknown" };
        return { kind: "ref", mod: binding.mod, name: binding.name };
      }
      case "object":
        return evalObjectLiteral(node, mod, env, seen);
      case "array": {
        const items = node.items.map((item) =>
          item.kind === "spread"
            ? { kind: "spread", value: evalNode(mod, item.value, env, seen) }
            : evalNode(mod, item, env, seen),
        );
        return { kind: "array", items };
      }
      case "call":
        return evalCall(node, mod, env, seen);
      case "member": {
        // `Schema.options[1].shape.config` is not a schema reference we need to expand.
        if (node.property === "shape" && node.object.kind === "member") return { kind: "unknown" };
        return { kind: "unknown" };
      }
      case "index":
        return { kind: "unknown" };
      case "arrow":
        return { kind: "arrow", body: node.body };
      default:
        return { kind: "unknown" };
    }
  }

  function referenceTarget(module, name, seen = new Set()) {
    const binding = resolveBinding(module, name, seen);
    if (!binding) return null;
    return { file: binding.mod.file, name: binding.name };
  }

  function fieldInfo(field, module, seen = new Set()) {
    const raw = field.schema;
    let refName = null;
    let refTarget = null;
    if (raw.kind === "ref") {
      const target = referenceTarget(raw.mod ?? module, raw.name);
      if (target) {
        refName = target.name;
        refTarget = target;
      }
    } else if (raw.kind === "array" && raw.item?.kind === "ref") {
      const target = referenceTarget(raw.item.mod ?? module, raw.item.name);
      if (target) {
        refName = target.name;
        refTarget = target;
      }
    }
    const resolved = resolveNode(raw, seen);
    const optional = Boolean(raw.optional || resolved.optional);
    const nullable = Boolean(raw.nullable || resolved.nullable);
    const isArray = raw.kind === "array" || resolved.kind === "array";
    let enumValues = null;
    if (resolved.kind === "enum") enumValues = resolved.values;
    else if (resolved.kind === "literal" && typeof resolved.value === "string") {
      enumValues = null;
    }
    return { refName, refTarget, optional, nullable, resolved, enumValues, isArray };
  }

  function collectObjectSchema(node, module, seen = new Set()) {
    const cached = node.__schemaInfo;
    if (cached) return cached;
    const fields = [];
    const refs = new Map();
    const refTargets = new Map();
    const refArrays = new Set();
    const optional = new Set();
    const nullable = new Set();
    const variantOnly = new Set();
    const enumFields = [];
    const seenField = new Set();
    const pushField = (field) => {
      if (seenField.has(field.name)) return;
      seenField.add(field.name);
      fields.push(field.name);
      const info = fieldInfo(field, module, seen);
      if (info.refName) {
        refs.set(field.name, info.refName);
        if (info.refTarget) refTargets.set(field.name, info.refTarget);
      }
      if (info.isArray) refArrays.add(field.name);
      if (info.optional) optional.add(field.name);
      if (info.nullable) nullable.add(field.name);
      if (info.enumValues) enumFields.push({ field: field.name, values: info.enumValues });
    };
    for (const field of node.kind === "object" ? node.fields : []) pushField(field);
    if (node.kind === "union") {
      const variants = (node.variants ?? [])
        .map((variant) => resolveNode(variant, seen))
        .filter((variant) => variant.kind === "object");
      if (node.extraFields) {
        for (const field of node.extraFields) pushField(field);
      }
      if (variants.length) {
        const allNames = [];
        const perVariant = variants.map((variant) => {
          const names = new Set(variant.fields.map((f) => f.name));
          for (const name of names) if (!allNames.includes(name)) allNames.push(name);
          return { variant, names };
        });
        for (const name of allNames) {
          let presentInAll = true;
          let anyOptional = false;
          let allNullable = true;
          let anyPresent = false;
          for (const { variant, names } of perVariant) {
            if (!names.has(name)) {
              presentInAll = false;
              continue;
            }
            const field = variant.fields.find((f) => f.name === name);
            const info = fieldInfo(field, module, seen);
            if (info.optional) anyOptional = true;
            if (!info.nullable) allNullable = false;
            anyPresent = true;
            if (info.refName && !refs.has(name)) {
              refs.set(name, info.refName);
              if (info.refTarget) refTargets.set(name, info.refTarget);
            }
          }
          if (!fields.includes(name) && anyPresent) {
            fields.push(name);
            if (!presentInAll || anyOptional) optional.add(name);
            if (allNullable) nullable.add(name);
            if (!presentInAll) {
              optional.add(name);
              variantOnly.add(name);
            }
          }
        }
      }
    } else if (node.kind === "intersection") {
      const left = resolveNode(node.left, seen);
      const right = resolveNode(node.right, seen);
      for (const part of [left, right]) {
        if (part.kind === "object") {
          for (const field of part.fields) pushField(field);
        }
      }
    }
    const info = {
      kind: node.kind,
      fields,
      refs,
      refTargets,
      refArrays,
      optional,
      nullable,
      variantOnly,
      enumFields,
      opaque: false,
    };
    try {
      Object.defineProperty(node, "__schemaInfo", { value: info, configurable: true });
    } catch {
      // Frozen/primitive nodes do not need caching.
    }
    return info;
  }

  function payloadNodeFor(node, module, seen = new Set()) {
    if (node.kind !== "object") return null;
    const payloadField = node.fields.find((field) => field.name === "payload");
    if (!payloadField) return null;
    return resolveNode(payloadField.schema, seen);
  }

  function messageFieldsView(node, module, seen = new Set()) {
    const base = collectObjectSchema(node, module, seen);
    if (node.kind !== "object" || !node.fields.some((f) => f.name === "payload")) {
      return { ...base, fields: base.fields.filter((f) => f !== "type" && f !== "payload") };
    }
    const payload = payloadNodeFor(node, module, seen);
    if (!payload) {
      return {
        ...base,
        fields: [],
        refs: new Map(),
        refTargets: new Map(),
        refArrays: new Set(),
        optional: new Set(),
        nullable: new Set(),
        variantOnly: new Set(),
        enumFields: [],
        opaque: true,
      };
    }
    let payloadResolved = payload;
    if (payloadResolved.kind === "ref") payloadResolved = resolveNode(payloadResolved, seen);
    if (
      payloadResolved.kind === "object" ||
      payloadResolved.kind === "union" ||
      payloadResolved.kind === "intersection"
    ) {
      const info = collectObjectSchema(payloadResolved, module, seen);
      return {
        ...info,
        fields: info.fields.filter((f) => f !== "type" && f !== "payload"),
        opaque: false,
      };
    }
    return {
      ...base,
      fields: [],
      refs: new Map(),
      refTargets: new Map(),
      refArrays: new Set(),
      optional: new Set(),
      nullable: new Set(),
      variantOnly: new Set(),
      enumFields: [],
      opaque: true,
    };
  }

  function keyOf(node, module, seen = new Set()) {
    const typeField = node.kind === "object" ? node.fields.find((f) => f.name === "type") : null;
    if (typeField) {
      const resolved = resolveNode(typeField.schema, seen);
      if (resolved.kind === "literal" && typeof resolved.value === "string") {
        return { key: resolved.value, kind: "type" };
      }
    }
    const statusField =
      node.kind === "object" ? node.fields.find((f) => f.name === "status") : null;
    if (statusField) {
      const resolved = resolveNode(statusField.schema, seen);
      if (resolved.kind === "literal" && typeof resolved.value === "string") {
        return { key: resolved.value, kind: "status" };
      }
    }
    return { key: null, kind: null };
  }

  function declarationNodes() {
    const out = [];
    for (const mod of modules.values()) {
      for (const [name, decl] of mod.declarations) {
        if (decl.kind !== "const") continue;
        if (!name.endsWith("Schema") && !name.startsWith("Session") && !name.startsWith("WS")) {
          continue;
        }
        out.push({ mod, name, decl });
      }
    }
    return out;
  }

  function schemaMap({ all = true } = {}) {
    const map = new Map();
    for (const { mod, name } of declarationNodes()) {
      const node = evalDeclaration(mod, name);
      if (!node || ["literal", "array", "external", "unknown", "functionRef"].includes(node.kind)) {
        continue;
      }
      const resolved = resolveNode(node);
      if (!["object", "union", "intersection"].includes(resolved.kind)) continue;
      const view = messageFieldsView(resolved, mod);
      const { key, kind } = keyOf(resolved, mod);
      const item = {
        schemaName: name,
        file: mod.file,
        key,
        kind,
        fields: view.fields,
        refs: view.refs,
        refTargets: view.refTargets,
        refArrays: view.refArrays,
        optional: view.optional,
        nullable: view.nullable,
        variantOnly: view.variantOnly,
        enumFields: view.enumFields,
        opaque: view.opaque,
      };
      map.set(name, item);
      void all;
    }
    return map;
  }

  function unionMemberEntries(unionName = "SessionInboundMessageSchema") {
    let unionDecl = null;
    for (const mod of modules.values()) {
      if (!mod.declarations.has(unionName)) continue;
      unionDecl = { mod, name: unionName };
      break;
    }
    if (!unionDecl) return [];
    const node = evalDeclaration(unionDecl.mod, unionDecl.name);
    const resolved = resolveNode(node);
    if (resolved.kind !== "union") return [];
    // Re-read the array literal to keep the local member names (import aliases included).
    const decl = unionDecl.mod.declarations.get(unionDecl.name);
    const raw = decl?.init;
    const arrayArg =
      raw?.kind === "call" &&
      raw.callee?.kind === "member" &&
      raw.callee.property === "discriminatedUnion"
        ? raw.args[1]
        : null;
    const members = [];
    if (arrayArg?.kind === "array") {
      for (const item of arrayArg.items) {
        if (item.kind !== "id") continue;
        const binding = resolveBinding(unionDecl.mod, item.name, new Set());
        members.push({
          schemaName: item.name,
          target: binding ? { mod: binding.mod, name: binding.name } : null,
        });
      }
    } else {
      for (const variant of resolved.variants ?? []) {
        if (variant.kind !== "ref") continue;
        members.push({
          schemaName: variant.name,
          target: { mod: variant.mod, name: variant.name },
        });
      }
    }
    return members;
  }

  function unionSchemaMap(unionName) {
    const map = new Map();
    for (const member of unionMemberEntries(unionName)) {
      if (!member.target) {
        map.set(member.schemaName, null);
        continue;
      }
      const node = evalDeclaration(member.target.mod, member.target.name);
      const resolved = resolveNode(node);
      const view = messageFieldsView(resolved, member.target.mod);
      const { key, kind } = keyOf(resolved, member.target.mod);
      map.set(member.schemaName, {
        schemaName: member.schemaName,
        declarationName: member.target.name,
        file: member.target.mod.file,
        key,
        kind,
        fields: view.fields,
        refs: view.refs,
        refTargets: view.refTargets,
        refArrays: view.refArrays,
        optional: view.optional,
        nullable: view.nullable,
        variantOnly: view.variantOnly,
        enumFields: view.enumFields,
        opaque: view.opaque,
      });
    }
    return map;
  }

  function memberSchemaMap(unionName) {
    const map = new Map();
    for (const member of unionMemberEntries(unionName)) {
      if (!member.target) {
        map.set(member.schemaName, null);
        continue;
      }
      const node = evalDeclaration(member.target.mod, member.target.name);
      const resolved = resolveNode(node);
      const rawView = collectObjectSchema(resolved, member.target.mod);
      const { key, kind } = keyOf(resolved, member.target.mod);
      map.set(member.schemaName, {
        schemaName: member.schemaName,
        declarationName: member.target.name,
        file: member.target.mod.file,
        key,
        kind,
        fields: rawView.fields,
        refs: rawView.refs,
        refTargets: rawView.refTargets,
        refArrays: rawView.refArrays,
        optional: rawView.optional,
        nullable: rawView.nullable,
        variantOnly: rawView.variantOnly,
        enumFields: rawView.enumFields,
        opaque: false,
      });
    }
    return map;
  }

  function schemaListRaw() {
    const out = [];
    for (const { mod, name } of declarationNodes()) {
      const node = evalDeclaration(mod, name);
      if (!node || ["literal", "array", "external", "unknown", "functionRef"].includes(node.kind)) {
        continue;
      }
      const resolved = resolveNode(node);
      if (!["object", "union", "intersection"].includes(resolved.kind)) continue;
      const { key, kind } = keyOf(resolved, mod);
      if (!key) continue;
      const rawInfo = collectObjectSchema(resolved, mod);
      out.push({
        schemaName: name,
        key,
        kind,
        fields: rawInfo.fields,
        enumFields: rawInfo.enumFields,
      });
    }
    return out;
  }

  return {
    files,
    modules,
    schemaMap,
    schemaListRaw,
    unionMemberEntries,
    unionSchemaMap,
    memberSchemaMap,
    resolveSpecifier: (fromFile, specifier) => resolveSpecifier(fromFile, specifier, fileSet),
    resolveNode,
    evalDeclaration,
  };
}

export function analyzeProtocolSource(source, file = "web/src/protocol/messages.ts") {
  return createProtocolProgram([[file, source]]);
}

export function analyzeProtocol(root) {
  const files = listProtocolFiles(root);
  const entries = files.map((file) => [file, fs.readFileSync(path.join(root, file), "utf8")]);
  return createProtocolProgram(entries);
}

// ---------------------------------------------------------------------------------------------
// Public helpers used by parity scripts and tests
// ---------------------------------------------------------------------------------------------

/** Parse schemas from a single source string (kept for the parity unit tests). */
export function parseSchemaMapFromSource(source) {
  const program = analyzeProtocolSource(source);
  return program.schemaMap();
}

export function parseProtocolSchemaListFromSource(source) {
  return analyzeProtocolSource(source).schemaListRaw();
}

export function unionMemberNamesFromSource(source, unionName) {
  const program = analyzeProtocolSource(source);
  const entries = program.unionMemberEntries(unionName);
  return new Set(entries.map((entry) => entry.schemaName));
}
