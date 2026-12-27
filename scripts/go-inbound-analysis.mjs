/**
 * Token-level Go model for the inbound protocol audit.
 *
 * Parsing a concatenated source dump loses package boundaries and lets a type mention
 * anywhere in a handler satisfy request fields. This module keeps each file's package and
 * imports, resolves struct declarations in their own package, and follows actual decodes of
 * the request payload plus field reads in the handler path that consumes them.
 */

const CONTROL_KEYWORDS = new Set([
  "if",
  "for",
  "switch",
  "select",
  "func",
  "return",
  "case",
  "range",
  "defer",
  "go",
]);

const MULTI_PUNCT = [
  "<<=",
  ">>=",
  "&^=",
  "...",
  ":=",
  "==",
  "!=",
  "<=",
  ">=",
  "&&",
  "||",
  "<-",
  "++",
  "--",
  "+=",
  "-=",
  "*=",
  "/=",
  "%=",
  "&=",
  "|=",
  "^=",
  "<<",
  ">>",
  "&^",
];

function isIdentStart(char) {
  return (
    char === "_" || (char >= "A" && char <= "Z") || (char >= "a" && char <= "z") || char > "\u007f"
  );
}

function isIdentPart(char) {
  return isIdentStart(char) || (char >= "0" && char <= "9");
}

function decodeGoString(body) {
  let out = "";
  for (let i = 0; i < body.length; i++) {
    const char = body[i];
    if (char !== "\\") {
      out += char;
      continue;
    }
    i++;
    const next = body[i];
    if (next === undefined) break;
    if (next === "n") out += "\n";
    else if (next === "r") out += "\r";
    else if (next === "t") out += "\t";
    else if (next === "\\") out += "\\";
    else if (next === '"') out += '"';
    else if (next === "'") out += "'";
    else if (next === "x") {
      out += String.fromCharCode(Number.parseInt(body.slice(i + 1, i + 3), 16));
      i += 2;
    } else if (next === "u") {
      out += String.fromCodePoint(Number.parseInt(body.slice(i + 1, i + 5), 16));
      i += 4;
    } else if (next === "U") {
      out += String.fromCodePoint(Number.parseInt(body.slice(i + 1, i + 9), 16));
      i += 8;
    } else if (next >= "0" && next <= "7") {
      const digits = body.slice(i, i + 3).match(/^[0-7]{1,3}/)?.[0] ?? next;
      out += String.fromCharCode(Number.parseInt(digits, 8));
      i += digits.length - 1;
    } else {
      out += next;
    }
  }
  return out;
}

function scanDoubleQuoted(source, start) {
  let i = start + 1;
  while (i < source.length && source[i] !== '"') {
    i += source[i] === "\\" ? 2 : 1;
  }
  return Math.min(source.length, i + 1);
}

function scanRawQuoted(source, start) {
  const end = source.indexOf("`", start + 1);
  return end === -1 ? source.length : end + 1;
}

function scanRuneLiteral(source, start) {
  let i = start + 1;
  while (i < source.length) {
    if (source[i] === "\\") {
      i += 2;
      continue;
    }
    if (source[i] === "'") return i + 1;
    i++;
  }
  return source.length;
}

function scanIdentifier(source, start) {
  let i = start + 1;
  while (i < source.length && isIdentPart(source[i])) i++;
  return i;
}

function scanNumber(source, start) {
  let i = start + 1;
  while (i < source.length && /[0-9A-Za-z_.]/.test(source[i])) i++;
  return i;
}

function countNewlines(source, start, end) {
  let count = 0;
  for (let i = start; i < end; i++) if (source[i] === "\n") count++;
  return count;
}

function stringToken(source, start, end, startLine) {
  const quote = source[start];
  const body = source.slice(start + 1, end - 1);
  const value = quote === "`" ? body.replace(/\r/g, "") : decodeGoString(body);
  const endLine = startLine + countNewlines(source, start, end);
  return {
    kind: "string",
    value,
    raw: source.slice(start, end),
    start,
    end,
    line: startLine,
    endLine,
  };
}

function tokenAt(source, kind, start, end, startLine) {
  return {
    kind,
    value: source.slice(start, end),
    start,
    end,
    line: startLine,
    endLine: startLine + countNewlines(source, start, end),
  };
}

export function tokenizeGo(source) {
  const tokens = [];
  let i = 0;
  let line = 1;
  while (i < source.length) {
    const char = source[i];
    if (char === "\n") {
      line++;
      i++;
      continue;
    }
    if (char === " " || char === "\t" || char === "\r") {
      i++;
      continue;
    }
    if (char === "/" && source[i + 1] === "/") {
      const next = source.indexOf("\n", i + 2);
      i = next === -1 ? source.length : next;
      continue;
    }
    if (char === "/" && source[i + 1] === "*") {
      const end = source.indexOf("*/", i + 2);
      const stop = end === -1 ? source.length : end + 2;
      line += countNewlines(source, i, stop);
      i = stop;
      continue;
    }
    const start = i;
    const startLine = line;
    let token;
    if (char === '"' || char === "`") {
      const end = char === '"' ? scanDoubleQuoted(source, i) : scanRawQuoted(source, i);
      token = stringToken(source, start, end, startLine);
      line = token.endLine;
      i = end;
    } else if (char === "'") {
      const end = scanRuneLiteral(source, i);
      token = tokenAt(source, "rune", start, end, startLine);
      line += countNewlines(source, start, end);
      i = end;
    } else if (isIdentStart(char)) {
      i = scanIdentifier(source, i);
      token = tokenAt(source, "ident", start, i, startLine);
    } else if (char >= "0" && char <= "9") {
      i = scanNumber(source, i);
      token = tokenAt(source, "number", start, i, startLine);
    } else {
      const multi = MULTI_PUNCT.find((punct) => source.startsWith(punct, i));
      i += multi ? multi.length : 1;
      token = tokenAt(source, "punct", start, i, startLine);
    }
    tokens.push(token);
  }
  return tokens;
}

function matchBrackets(tokens) {
  const pairs = new Map();
  const stack = [];
  const openers = { "(": ")", "[": "]", "{": "}" };
  for (let i = 0; i < tokens.length; i++) {
    const value = tokens[i].value;
    if (
      tokens[i].kind !== "punct" ||
      !(openers[value] || value === ")" || value === "]" || value === "}")
    ) {
      continue;
    }
    if (openers[value]) {
      stack.push({ value, index: i });
      continue;
    }
    const matchIndex = stack.findLastIndex((entry) => openers[entry.value] === value);
    if (matchIndex === -1) continue;
    const open = stack[matchIndex];
    stack.splice(matchIndex, 1);
    pairs.set(open.index, i);
    pairs.set(i, open.index);
  }
  return pairs;
}

function buildBraceParents(tokens, pairs) {
  const parents = Array.from({ length: tokens.length }, () => -1);
  const stack = [];
  for (let i = 0; i < tokens.length; i++) {
    const value = tokens[i].value;
    if (value === "{" && pairs.has(i)) {
      parents[i] = stack.at(-1) ?? -1;
      stack.push(i);
      continue;
    }
    if (value === "}" && pairs.has(i)) {
      if (stack.at(-1) === pairs.get(i)) stack.pop();
      parents[i] = stack.at(-1) ?? -1;
      continue;
    }
    parents[i] = stack.at(-1) ?? -1;
  }
  return parents;
}

function enclosingBrace(tokens, pairs, parents, tokenIndex) {
  let current = parents[tokenIndex];
  while (current !== -1) {
    const end = pairs.get(current);
    if (end !== undefined && current > tokenIndex) return current;
    if (end !== undefined && current < tokenIndex && tokenIndex < end) return current;
    current = parents[current];
  }
  return -1;
}

function normalizeTypeTokens(tokens, start, end) {
  return tokens
    .slice(start, end)
    .map((token) => token.value)
    .join("");
}

function makeTypeRef(file, tokens, start, end) {
  return {
    file,
    tokens: tokens.slice(start, end),
    text: normalizeTypeTokens(tokens, start, end),
  };
}

function otherType(file) {
  return { kind: "other", file };
}

function consumeBracketType(file, tokens, pairs, pos, limit) {
  const close = pairs.get(pos);
  const elemStart = close !== undefined ? close + 1 : pos + 1;
  const elem = consumeTypeExpr(file, tokens, pairs, elemStart, limit);
  return { type: { kind: "slice", elem: elem.type, file }, end: elem.end };
}

function consumeMapType(file, tokens, pairs, pos, limit) {
  if (tokens[pos + 1]?.value !== "[" || !pairs.has(pos + 1)) {
    return { type: otherType(file), end: pos + 1 };
  }
  const keyClose = pairs.get(pos + 1);
  const valueType = consumeTypeExpr(file, tokens, pairs, keyClose + 1, limit);
  return {
    type: {
      kind: "map",
      key: makeTypeRef(file, tokens, pos + 2, keyClose),
      elem: valueType.type,
      file,
    },
    end: valueType.end,
  };
}

function consumeStructType(file, tokens, pairs, pos, limit) {
  const brace = pos + 1;
  if (tokens[brace]?.value !== "{" || !pairs.has(brace) || pairs.get(brace) >= limit) {
    return { type: otherType(file), end: Math.min(pos + 1, limit) };
  }
  const close = pairs.get(brace);
  const fields = parseStructFields(file, tokens, pairs, brace + 1, close);
  return { type: { kind: "struct", fields, file }, end: close + 1 };
}

function consumeInterfaceType(file, tokens, pairs, pos, limit) {
  const brace = pos + 1;
  if (tokens[brace]?.value !== "{" || !pairs.has(brace) || pairs.get(brace) >= limit) {
    return { type: otherType(file), end: Math.min(pos + 1, limit) };
  }
  return { type: { kind: "interface", file }, end: pairs.get(brace) + 1 };
}

function consumeFuncType(file, tokens, pairs, pos, limit) {
  let next = pos + 1;
  if (tokens[next]?.value === "(" && pairs.has(next)) next = pairs.get(next) + 1;
  while (next < limit) {
    const candidate = tokens[next];
    if (candidate.value === "{" || candidate.value === "}" || candidate.value === ";") break;
    if (candidate.line > tokens[next - 1]?.endLine) break;
    const part = consumeTypeExpr(file, tokens, pairs, next, limit);
    next = part.end;
    if (
      next < limit &&
      tokens[next].kind !== "ident" &&
      tokens[next].value !== "*" &&
      tokens[next].value !== "["
    )
      break;
  }
  return { type: otherType(file), end: Math.min(next, limit) };
}

function consumeNamedType(file, tokens, pairs, pos, limit) {
  const token = tokens[pos];
  let next = pos + 1;
  let qualifier = null;
  let name = token.value;
  if (tokens[next]?.value === "." && tokens[next + 1]?.kind === "ident") {
    qualifier = token.value;
    name = tokens[next + 1].value;
    next += 2;
  }
  if (tokens[next]?.value === "[" && pairs.has(next) && pairs.get(next) < limit) {
    next = pairs.get(next) + 1;
  }
  return {
    type: {
      kind: "named",
      qualifier,
      name,
      file,
      tokens: tokens.slice(pos, next),
      text: normalizeTypeTokens(tokens, pos, next),
    },
    end: next,
  };
}

function consumePunctType(file, tokens, pairs, pos, limit) {
  const value = tokens[pos].value;
  if (value === "*") {
    const inner = consumeTypeExpr(file, tokens, pairs, pos + 1, limit);
    return { type: { kind: "pointer", elem: inner.type, file }, end: inner.end };
  }
  if (value === "...") {
    const inner = consumeTypeExpr(file, tokens, pairs, pos + 1, limit);
    return { type: inner.type, end: inner.end };
  }
  if (value === "(") {
    const close = pairs.get(pos);
    if (close === undefined || close >= limit) return { type: otherType(file), end: pos + 1 };
    const inner = consumeTypeExpr(file, tokens, pairs, pos + 1, close);
    return { type: inner.type, end: close + 1 };
  }
  if (value === "[") return consumeBracketType(file, tokens, pairs, pos, limit);
  return { type: otherType(file), end: pos + 1 };
}

function consumeIdentType(file, tokens, pairs, pos, limit) {
  const value = tokens[pos].value;
  if (value === "struct") return consumeStructType(file, tokens, pairs, pos, limit);
  if (value === "interface") return consumeInterfaceType(file, tokens, pairs, pos, limit);
  if (value === "map") return consumeMapType(file, tokens, pairs, pos, limit);
  if (value === "chan" || value === "<-") {
    let next = pos + 1;
    if (value === "chan" && tokens[next]?.value === "<-") next++;
    const inner = consumeTypeExpr(file, tokens, pairs, next, limit);
    return { type: otherType(file), end: inner.end };
  }
  if (value === "func") return consumeFuncType(file, tokens, pairs, pos, limit);
  return consumeNamedType(file, tokens, pairs, pos, limit);
}

function consumeTypeExpr(file, tokens, pairs, pos, limit) {
  const token = tokens[pos];
  if (!token || pos >= limit) return { type: otherType(file), end: pos };
  if (token.kind === "punct") return consumePunctType(file, tokens, pairs, pos, limit);
  if (token.kind === "ident") return consumeIdentType(file, tokens, pairs, pos, limit);
  return { type: otherType(file), end: pos + 1 };
}

function parseStructTag(raw) {
  const match = raw.match(/(?:^|\s)json:"((?:\\.|[^"\\])*)"/);
  if (!match) return null;
  const name = match[1].split(",")[0];
  return { name, ignore: name === "-" };
}

function fieldTagInfo(tokens, index, end) {
  if (index >= end) return { tag: null, end: index };
  if (tokens[index]?.kind !== "string") return { tag: null, end: index };
  return { tag: tokens[index], end: index + 1 };
}

function namedFieldRecord(name, fieldType, parsedTag) {
  if (parsedTag?.ignore) return null;
  const jsonName = parsedTag && parsedTag.name !== "" ? parsedTag.name : name;
  return {
    goName: name,
    jsonName,
    type: fieldType,
    embedded: false,
    hasTag: Boolean(parsedTag),
  };
}

function embeddedFieldRecord(fieldType, parsedTag) {
  const tagged = parsedTag && !parsedTag.ignore && parsedTag.name !== "";
  return {
    goName: "",
    jsonName: tagged ? parsedTag.name : null,
    type: fieldType,
    embedded: true,
    hasTag: Boolean(parsedTag && !parsedTag.ignore),
  };
}

function parseNamedField(file, tokens, pairs, start, end) {
  const names = [tokens[start].value];
  let pos = start + 1;
  while (tokens[pos]?.value === "," && tokens[pos + 1]?.kind === "ident") {
    names.push(tokens[pos + 1].value);
    pos += 2;
  }
  const typeResult = consumeTypeExpr(file, tokens, pairs, pos, end);
  const tagInfo = fieldTagInfo(tokens, typeResult.end, end);
  const parsedTag = tagInfo.tag ? parseStructTag(tagInfo.tag.value) : null;
  const fields = names
    .map((name) => namedFieldRecord(name, typeResult.type, parsedTag))
    .filter(Boolean);
  return { fields, end: tagInfo.end };
}

function parseEmbeddedField(file, tokens, pairs, start, end) {
  const typeResult = consumeTypeExpr(file, tokens, pairs, start, end);
  const tagInfo = fieldTagInfo(tokens, typeResult.end, end);
  const parsedTag = tagInfo.tag ? parseStructTag(tagInfo.tag.value) : null;
  return { fields: [embeddedFieldRecord(typeResult.type, parsedTag)], end: tagInfo.end };
}

function startsEmbeddedField(tokens, start, end) {
  const first = tokens[start];
  if (first.kind !== "ident" && first.value !== "*") return false;
  if (first.value === "*") return true;
  if (start + 1 >= end) return true;
  const next = tokens[start + 1];
  if (next.value === ".") return true;
  if (next.kind === "string" || next.value === ";" || next.value === "}") return true;
  if (next.line > first.endLine) return true;
  return false;
}

function parseOneStructField(file, tokens, pairs, start, end) {
  if (startsEmbeddedField(tokens, start, end)) {
    return parseEmbeddedField(file, tokens, pairs, start, end);
  }
  if (tokens[start].kind !== "ident") return { fields: [], end: start + 1 };
  return parseNamedField(file, tokens, pairs, start, end);
}

function parseStructFields(file, tokens, pairs, start, end) {
  const fields = [];
  let pos = start;
  while (pos < end) {
    while (pos < end && tokens[pos].value === ";") pos++;
    if (pos >= end) break;
    const parsed = parseOneStructField(file, tokens, pairs, pos, end);
    fields.push(...parsed.fields);
    pos = parsed.end > pos ? parsed.end : pos + 1;
  }
  return fields;
}

function splitParamSegments(tokens, open, close) {
  const segments = [];
  let segmentStart = open + 1;
  let depth = 0;
  for (let i = open + 1; i < close; i++) {
    const value = tokens[i].value;
    if (tokens[i].kind !== "punct") continue;
    if (value === "(" || value === "[" || value === "{") depth++;
    else if (value === ")" || value === "]" || value === "}") depth--;
    else if (value === "," && depth === 0) {
      segments.push([segmentStart, i]);
      segmentStart = i + 1;
    }
  }
  if (segmentStart < close) segments.push([segmentStart, close]);
  return segments;
}

function classifyParamSegment(file, tokens, start, end) {
  const slice = tokens.slice(start, end);
  if (slice.length === 1 && slice[0].kind === "ident")
    return { kind: "single", value: slice[0].value };
  if (
    slice.length >= 2 &&
    slice[0].kind === "ident" &&
    slice[1].value !== "." &&
    slice[1].value !== "["
  ) {
    return {
      kind: "named",
      name: slice[0].value,
      typeRef: makeTypeRef(file, tokens, start + 1, end),
    };
  }
  return { kind: "type", typeRef: makeTypeRef(file, tokens, start, end) };
}

function flushPendingParams(params, pendingRanges, tokens, file, typeRef) {
  for (const [start, end] of pendingRanges) {
    const slice = tokens.slice(start, end);
    params.push({ name: slice[0].value, typeRef });
  }
}

function flushPendingTypes(params, pendingRanges, tokens, file) {
  for (const [start, end] of pendingRanges) {
    params.push({ name: "", typeRef: makeTypeRef(file, tokens, start, end) });
  }
}

function parseParams(file, tokens, pairs, open, close) {
  const params = [];
  if (open + 1 >= close) return params;
  let pendingRanges = [];
  for (const [start, end] of splitParamSegments(tokens, open, close)) {
    if (start >= end) continue;
    const segment = classifyParamSegment(file, tokens, start, end);
    if (segment.kind === "single") {
      pendingRanges.push([start, end]);
      continue;
    }
    if (segment.kind === "named") {
      flushPendingParams(params, pendingRanges, tokens, file, segment.typeRef);
      pendingRanges = [];
      params.push({ name: segment.name, typeRef: segment.typeRef });
      continue;
    }
    flushPendingParams(params, pendingRanges, tokens, file, segment.typeRef);
    pendingRanges = [];
    params.push({ name: "", typeRef: segment.typeRef });
  }
  flushPendingTypes(params, pendingRanges, tokens, file);
  return params;
}

function parseImportSpecs(tokens, start, end) {
  const specs = [];
  let pos = start;
  while (pos < end) {
    while (pos < end && tokens[pos].value === ";") pos++;
    if (pos >= end) break;
    let alias = null;
    if (tokens[pos].kind === "ident" || tokens[pos].value === ".") {
      alias = tokens[pos].value;
      pos++;
    }
    if (tokens[pos]?.kind === "string") {
      specs.push({ alias, path: tokens[pos].value });
      pos++;
    } else {
      pos++;
    }
  }
  return specs;
}

function computeDepthBefore(tokens) {
  const depths = Array.from({ length: tokens.length }, () => 0);
  let depth = 0;
  for (let i = 0; i < tokens.length; i++) {
    depths[i] = depth;
    const value = tokens[i].value;
    if (tokens[i].kind !== "punct") continue;
    if (value === "(" || value === "[" || value === "{") depth++;
    else if (value === ")" || value === "]" || value === "}") depth = Math.max(0, depth - 1);
  }
  return depths;
}

function addTypeSpec(file, tokens, pairs, start, limit) {
  const cleanStart = skipSemicolons(tokens, start, limit);
  if (cleanStart >= limit || tokens[cleanStart].kind !== "ident") return cleanStart + 1;
  const name = tokens[cleanStart].value;
  let pos = cleanStart + 1;
  let alias = false;
  if (tokens[pos]?.value === "=") {
    alias = true;
    pos++;
  }
  const result = consumeTypeExpr(file, tokens, pairs, pos, limit);
  file.types.set(name, { name, alias, type: result.type, file });
  return result.end > cleanStart ? result.end : cleanStart + 1;
}

function skipSemicolons(tokens, pos, end) {
  let current = pos;
  while (current < end && tokens[current].value === ";") current++;
  return current;
}

function parseTypeDeclAt(file, tokens, pairs, index) {
  if (tokens[index + 1]?.value === "(" && pairs.has(index + 1)) {
    const close = pairs.get(index + 1);
    let pos = index + 2;
    while (pos < close) pos = addTypeSpec(file, tokens, pairs, pos, close);
    return close + 1;
  }
  if (tokens[index + 1]?.kind !== "ident") return index + 1;
  return addTypeSpec(file, tokens, pairs, index + 1, tokens.length);
}

function parseImportDecl(file, tokens, pairs, index) {
  if (tokens[index + 1]?.value === "(" && pairs.has(index + 1)) {
    const close = pairs.get(index + 1);
    file.imports.push(...parseImportSpecs(tokens, index + 2, close));
    return close + 1;
  }
  let pos = index + 1;
  let alias = null;
  if (tokens[pos]?.kind === "ident" || tokens[pos]?.value === ".") {
    alias = tokens[pos].value;
    pos++;
  }
  if (tokens[pos]?.kind === "string") {
    file.imports.push({ alias, path: tokens[pos].value });
    return pos + 1;
  }
  return pos;
}

function parseReceiverInfo(tokens, pairs, pos) {
  if (tokens[pos]?.value !== "(" || !pairs.has(pos)) {
    return { receiverType: null, receiverName: null, next: pos };
  }
  const close = pairs.get(pos);
  let receiverType = null;
  for (let r = close - 1; r > pos; r--) {
    if (tokens[r].kind === "ident") {
      receiverType = tokens[r].value;
      break;
    }
  }
  let receiverName = null;
  const first = tokens[pos + 1];
  if (first?.kind === "ident" && pos + 2 < close) {
    const second = tokens[pos + 2];
    if (second.kind === "ident" || second.value === "*") receiverName = first.value;
  }
  return { receiverType, receiverName, next: close + 1 };
}

function canContinueReturnType(tokens, scan) {
  const candidate = tokens[scan];
  if (candidate.value === "struct" || candidate.value === "interface") return true;
  if (
    candidate.value === "{" ||
    candidate.value === "(" ||
    candidate.value === "map" ||
    candidate.value === "chan" ||
    candidate.value === "*"
  ) {
    return true;
  }
  return false;
}

function findFunctionBodyStart(tokens, pairs, start) {
  let scan = start;
  while (scan < tokens.length) {
    const candidate = tokens[scan];
    if (
      candidate.value === "{" &&
      tokens[scan - 1]?.value !== "struct" &&
      tokens[scan - 1]?.value !== "interface"
    ) {
      return scan;
    }
    if (candidate.value === "{" && pairs.has(scan)) {
      scan = pairs.get(scan) + 1;
      continue;
    }
    if (
      candidate.kind === "ident" &&
      candidate.value === "func" &&
      tokens[scan - 1]?.value === "return"
    ) {
      scan++;
      continue;
    }
    if (candidate.line > tokens[scan - 1]?.endLine && !canContinueReturnType(tokens, scan)) break;
    scan++;
  }
  return -1;
}

function parseFuncDeclAt(file, filePath, tokens, pairs, index) {
  const receiver = parseReceiverInfo(tokens, pairs, index + 1);
  let pos = receiver.next;
  if (tokens[pos]?.kind !== "ident") return pos;
  const name = tokens[pos].value;
  pos++;
  if (tokens[pos]?.value !== "(" || !pairs.has(pos)) return pos;
  const paramsClose = pairs.get(pos);
  const params = parseParams(file, tokens, pairs, pos, paramsClose);
  const bodyStart = findFunctionBodyStart(tokens, pairs, paramsClose + 1);
  if (bodyStart === -1 || !pairs.has(bodyStart)) {
    return Math.max(paramsClose + 1, bodyStart === -1 ? paramsClose + 1 : bodyStart);
  }
  const bodyEnd = pairs.get(bodyStart);
  file.funcs.push({
    id: `${filePath}:${name}:${index}`,
    name,
    receiverType: receiver.receiverType,
    receiverName: receiver.receiverName,
    params,
    file,
    bodyStart,
    bodyEnd,
    declStart: index,
  });
  return bodyEnd + 1;
}

function parseFile(filePath, source, { handlerFile }) {
  const tokens = tokenizeGo(source);
  const pairs = matchBrackets(tokens);
  const parents = buildBraceParents(tokens, pairs);
  const file = {
    path: filePath,
    source,
    tokens,
    pairs,
    parents,
    depthBefore: computeDepthBefore(tokens),
    packageName: "server",
    imports: [],
    importAliases: new Map(),
    jsonAliases: new Set(["json"]),
    types: new Map(),
    funcs: [],
    handlerFile,
  };
  let i = 0;
  while (i < tokens.length) {
    const token = tokens[i];
    if (token.kind === "ident" && token.value === "package" && tokens[i + 1]?.kind === "ident") {
      file.packageName = tokens[i + 1].value;
      i += 2;
    } else if (token.kind === "ident" && token.value === "import") {
      i = parseImportDecl(file, tokens, pairs, i);
    } else if (token.kind === "ident" && token.value === "type") {
      i = parseTypeDeclAt(file, tokens, pairs, i);
    } else if (token.kind === "ident" && token.value === "func") {
      i = parseFuncDeclAt(file, filePath, tokens, pairs, i);
    } else if (token.kind === "punct" && token.value === "{" && pairs.has(i)) {
      i = pairs.get(i) + 1;
    } else {
      i++;
    }
  }
  return file;
}

function packageKeyForPath(filePath) {
  if (filePath === "<memory>") return "<memory>";
  const normalized = filePath.replace(/\\/g, "/");
  const index = normalized.lastIndexOf("/");
  return index === -1 ? "" : normalized.slice(0, index);
}

function registerFileInPackage(project, file) {
  const key = packageKeyForPath(file.path);
  file.packageKey = key;
  project.files.set(file.path, file);
  if (!project.packages.has(key)) {
    project.packages.set(key, {
      key,
      dir: key,
      name: file.packageName,
      files: [],
      types: new Map(),
      funcs: [],
    });
  }
  const pkg = project.packages.get(key);
  pkg.files.push(file);
  pkg.name = file.packageName;
  for (const [name, def] of file.types) pkg.types.set(name, def);
  for (const fn of file.funcs) pkg.funcs.push(fn);
}

function resolveOneImport(project, file, spec) {
  const alias = spec.alias && spec.alias !== "_" && spec.alias !== "." ? spec.alias : null;
  if (spec.path === "encoding/json") {
    file.jsonAliases.add(alias ?? "json");
    if (alias) file.importAliases.set(alias, { path: spec.path, packageKey: null });
    return;
  }
  const targetKey = resolveImportPackageKey(project, spec.path);
  const targetPkg = targetKey !== null ? project.packages.get(targetKey) : null;
  const resolvedAlias = alias ?? targetPkg?.name ?? spec.path.split("/").pop();
  file.importAliases.set(resolvedAlias, { path: spec.path, packageKey: targetKey });
  if (spec.path.endsWith("/json")) file.jsonAliases.add(resolvedAlias);
}

function pruneJsonAliases(file) {
  if (file.imports.length === 0) return;
  const hasJsonImport = [...file.importAliases.values()].some(
    (entry) => entry.path === "encoding/json",
  );
  if (!hasJsonImport) return;
  for (const alias of file.jsonAliases) {
    const entry = file.importAliases.get(alias);
    if (entry && entry.path !== "encoding/json") file.jsonAliases.delete(alias);
  }
}

function resolveFileImports(project, file) {
  for (const spec of file.imports) resolveOneImport(project, file, spec);
  pruneJsonAliases(file);
}

function registerClause(project, file, fn, clause) {
  clause.file = file;
  clause.func = fn;
  clause.packageKey = file.packageKey;
  project.allClauses.push(clause);
  for (const label of clause.labels) {
    project.handledLabels.add(label);
    if (!project.clausesByLabel.has(label)) project.clausesByLabel.set(label, []);
    project.clausesByLabel.get(label).push(clause);
  }
}

function indexFileClauses(project, file) {
  const filePkg = project.packages.get(file.packageKey);
  for (const fn of file.funcs) {
    const clauses = findSwitchClauses(file, fn);
    for (const clause of clauses) registerClause(project, file, fn, clause);
    filePkg.clauses = filePkg.clauses ?? [];
    filePkg.clauses.push(...clauses);
  }
}

function buildProject(files, { modulePath = null } = {}) {
  const project = {
    modulePath,
    files: new Map(),
    packages: new Map(),
    clausesByLabel: new Map(),
    handledLabels: new Set(),
    allClauses: [],
  };
  for (const file of files) registerFileInPackage(project, file);
  for (const file of files) resolveFileImports(project, file);
  for (const file of files) {
    if (file.handlerFile) indexFileClauses(project, file);
  }
  return project;
}

function resolveImportPackageKey(project, importPath) {
  if (project.modulePath && importPath.startsWith(`${project.modulePath}/`)) {
    const key = importPath.slice(project.modulePath.length + 1);
    if (project.packages.has(key)) return key;
  }
  const segments = importPath.split("/");
  for (let start = 0; start < segments.length; start++) {
    const candidate = segments.slice(start).join("/");
    if (project.packages.has(candidate)) return candidate;
  }
  return null;
}

function isSwitchBodyBrace(file, brace) {
  const tokens = file.tokens;
  if (tokens[brace]?.value !== "{") return false;
  let pos = brace - 1;
  while (pos >= 0) {
    const token = tokens[pos];
    if (token.kind === "ident" && token.value === "switch") return true;
    if (
      token.kind === "punct" &&
      (token.value === ";" || token.value === "{" || token.value === "}")
    )
      return false;
    if (token.kind === "ident" && (token.value === "case" || token.value === "default"))
      return false;
    if (token.kind === "punct" && (token.value === ")" || token.value === "]")) {
      if (file.pairs.has(pos)) {
        pos = file.pairs.get(pos) - 1;
        continue;
      }
    }
    if (
      token.line < tokens[pos + 1].line &&
      token.kind === "ident" &&
      CONTROL_KEYWORDS.has(token.value)
    ) {
      pos--;
      continue;
    }
    pos--;
  }
  return false;
}

function findSwitchBodyStart(tokens, pairs, start, limit) {
  let scan = start;
  while (scan < limit) {
    const value = tokens[scan].value;
    if (value === "{" && pairs.has(scan)) return scan;
    if ((value === "(" || value === "[") && pairs.has(scan)) {
      scan = pairs.get(scan) + 1;
      continue;
    }
    scan++;
  }
  return -1;
}

function findCaseColon(tokens, pairs, start, limit) {
  let pos = start;
  while (pos < limit) {
    const candidate = tokens[pos];
    if (
      candidate.kind === "punct" &&
      (candidate.value === "(" || candidate.value === "[" || candidate.value === "{")
    ) {
      if (pairs.has(pos)) {
        pos = pairs.get(pos) + 1;
        continue;
      }
    }
    if (candidate.kind === "punct" && candidate.value === ":") return pos;
    pos++;
  }
  return -1;
}

function caseLabelsBetween(tokens, start, end) {
  const labels = [];
  for (let pos = start; pos < end; pos++) {
    if (tokens[pos].kind === "string" && tokens[pos - 1]?.value !== ".")
      labels.push(tokens[pos].value);
  }
  return labels;
}

function findNextClauseToken(tokens, pairs, start, limit) {
  let pos = start;
  while (pos < limit) {
    const candidate = tokens[pos];
    if (
      candidate.kind === "punct" &&
      (candidate.value === "(" || candidate.value === "[" || candidate.value === "{")
    ) {
      if (pairs.has(pos)) {
        pos = pairs.get(pos) + 1;
        continue;
      }
    }
    if (candidate.kind === "ident" && (candidate.value === "case" || candidate.value === "default"))
      return pos;
    pos++;
  }
  return limit;
}

function prefixRangesForClause(file, enclosing, switchToken, switchBodyStart) {
  const ancestors = [];
  let ancestor = enclosing;
  while (ancestor !== -1) {
    ancestors.unshift(ancestor);
    ancestor = file.parents[ancestor];
  }
  const ranges = [];
  for (let a = 0; a < ancestors.length; a++) {
    const brace = ancestors[a];
    if (isSwitchBodyBrace(file, brace)) continue;
    const start = brace + 1;
    const end = a + 1 < ancestors.length ? ancestors[a + 1] : switchToken;
    if (end > start) ranges.push({ start, end });
  }
  if (switchBodyStart > switchToken) ranges.push({ start: switchToken, end: switchBodyStart });
  return ranges;
}

function parseClauseAt(file, info, pos, bodyEnd) {
  const tokens = file.tokens;
  const pairs = file.pairs;
  const token = tokens[pos];
  if (token.kind !== "ident" || (token.value !== "case" && token.value !== "default")) return null;
  const colon = findCaseColon(tokens, pairs, pos + 1, bodyEnd);
  if (colon === -1) return null;
  const labels = token.value === "case" ? caseLabelsBetween(tokens, pos + 1, colon) : [];
  const nextClause = findNextClauseToken(tokens, pairs, colon + 1, bodyEnd);
  return {
    clause: {
      tokenStart: pos,
      labels,
      bodyStart: colon + 1,
      bodyEnd: nextClause,
      switchToken: info.switchToken,
      switchBodyStart: info.bodyStart,
      switchBodyEnd: info.bodyEnd,
      prefixRanges: prefixRangesForClause(file, info.enclosing, info.switchToken, info.bodyStart),
      prefixStart: info.enclosing + 1,
      prefixEnd: info.switchToken,
      enclosingStart: info.enclosing,
      enclosingEnd: pairs.get(info.enclosing),
    },
    next: nextClause,
  };
}

function parseSwitchClauses(file, info) {
  const tokens = file.tokens;
  const pairs = file.pairs;
  const clauses = [];
  let pos = info.bodyStart + 1;
  while (pos < info.bodyEnd) {
    const token = tokens[pos];
    if (
      token.kind === "punct" &&
      (token.value === "{" || token.value === "(" || token.value === "[")
    ) {
      if (pairs.has(pos)) {
        pos = pairs.get(pos) + 1;
        continue;
      }
    }
    const parsed = parseClauseAt(file, info, pos, info.bodyEnd);
    if (parsed) {
      clauses.push(parsed.clause);
      pos = parsed.next;
      continue;
    }
    pos++;
  }
  return clauses;
}

function findSwitchClauses(file, fn) {
  const tokens = file.tokens;
  const pairs = file.pairs;
  const clauses = [];
  for (let i = fn.bodyStart + 1; i < fn.bodyEnd; i++) {
    if (tokens[i].kind !== "ident" || tokens[i].value !== "switch") continue;
    const bodyStart = findSwitchBodyStart(tokens, pairs, i + 1, fn.bodyEnd);
    if (bodyStart === -1) continue;
    const bodyEnd = pairs.get(bodyStart);
    if (bodyEnd === undefined) continue;
    const enclosing = enclosingBrace(tokens, pairs, file.parents, i);
    if (enclosing === -1) continue;
    clauses.push(...parseSwitchClauses(file, { switchToken: i, bodyStart, bodyEnd, enclosing }));
  }
  return clauses;
}

function resolveNamedType(project, type, seen = new Set()) {
  if (!type) return null;
  if (type.kind === "struct") return type;
  if (type.kind === "pointer") return resolveNamedType(project, type.elem, seen);
  if (type.kind !== "named") return type.kind === "map" ? type : null;
  const file = type.file;
  let pkgKey = file.packageKey;
  if (type.qualifier) {
    const imported = file.importAliases.get(type.qualifier);
    if (!imported || imported.packageKey === null) return null;
    pkgKey = imported.packageKey;
  }
  const pkg = project.packages.get(pkgKey);
  if (!pkg) return null;
  const key = `${pkgKey}:${type.name}`;
  if (seen.has(key)) return null;
  seen.add(key);
  const def = pkg.types.get(type.name);
  if (!def) return null;
  return resolveNamedType(project, def.type, seen);
}

function unwrapPointerType(type) {
  let current = type;
  while (current?.kind === "pointer") current = current.elem;
  return current;
}

function structFieldsForType(project, type, seen = new Set()) {
  const origin = unwrapPointerType(type);
  const resolved = resolveNamedType(project, type);
  if (!resolved) return null;
  if (resolved.kind === "map") return { kind: "map", type: resolved };
  if (resolved.kind !== "struct") return null;
  const fields = new Map();
  collectStructFields(project, resolved, fields, seen);
  return {
    kind: "struct",
    fields,
    typeName: origin?.kind === "named" ? origin.name : null,
    typePackageKey: resolved.file?.packageKey ?? null,
  };
}

function collectEmbeddedField(project, field, out, seen) {
  if (field.jsonName) {
    out.set(field.jsonName, {
      jsonName: field.jsonName,
      goName: field.goName,
      type: field.type,
      embedded: true,
    });
    return;
  }
  const embedded = resolveNamedType(project, field.type);
  if (!embedded || embedded.kind !== "struct" || seen.has(embedded)) return;
  seen.add(embedded);
  collectStructFields(project, embedded, out, seen);
}

function collectStructFields(project, structType, out, seen) {
  for (const field of structType.fields ?? []) {
    if (field.embedded) {
      collectEmbeddedField(project, field, out, seen);
      continue;
    }
    if (!field.jsonName) continue;
    out.set(field.jsonName, {
      jsonName: field.jsonName,
      goName: field.goName,
      type: field.type,
      embedded: false,
    });
  }
}

function parseTypeFromInit(file, tokens, pairs, start, end) {
  let pos = start;
  if (tokens[pos]?.value === "&") pos++;
  if (
    tokens[pos]?.kind === "ident" &&
    tokens[pos].value === "new" &&
    tokens[pos + 1]?.value === "(" &&
    pairs.has(pos + 1)
  ) {
    const close = pairs.get(pos + 1);
    const inner = consumeTypeExpr(file, tokens, pairs, pos + 2, close);
    if (inner.end !== close) return null;
    return { type: { kind: "pointer", elem: inner.type, file }, end: close + 1 };
  }
  if (tokens[pos]?.kind !== "ident" && tokens[pos]?.value !== "*") return null;
  const parsed = consumeTypeExpr(file, tokens, pairs, pos, end);
  if (tokens[parsed.end]?.value !== "{") return null;
  return { type: parsed.type, end: parsed.end };
}

function expressionEnd(tokens, pairs, start, rangeEnd, stopOnControl) {
  let pos = start;
  while (pos < rangeEnd) {
    const candidate = tokens[pos];
    if (
      candidate.kind === "punct" &&
      (candidate.value === "(" || candidate.value === "[" || candidate.value === "{")
    ) {
      if (pairs.has(pos)) {
        pos = pairs.get(pos) + 1;
        continue;
      }
    }
    if (candidate.value === ";") break;
    if (pos > start && candidate.line > tokens[pos - 1].endLine) break;
    if (stopOnControl && candidate.kind === "ident" && CONTROL_KEYWORDS.has(candidate.value)) break;
    pos++;
  }
  return pos;
}

function declarationScope(file, fn, tokens, pairs, tokenIndex) {
  const scopeStart = enclosingBrace(tokens, pairs, file.parents, tokenIndex);
  return { scopeStart, scopeEnd: scopeStart === -1 ? fn.bodyEnd : pairs.get(scopeStart) };
}

function addDeclaration(declarations, file, fn, tokens, pairs, details) {
  const scope = declarationScope(file, fn, tokens, pairs, details.declToken);
  declarations.push({ ...details, ...scope, file, func: fn });
}

function parseVarDeclaration(file, fn, tokens, pairs, index, rangeEnd) {
  let pos = index + 1;
  const names = [];
  if (tokens[pos]?.kind === "ident") {
    names.push(tokens[pos].value);
    pos++;
    while (tokens[pos]?.value === "," && tokens[pos + 1]?.kind === "ident") {
      names.push(tokens[pos + 1].value);
      pos += 2;
    }
  }
  if (!names.length) return { declarations: [], next: index + 1 };
  let inferred = null;
  let typeResult = null;
  if (tokens[pos]?.value === "=") {
    const rhsEnd = expressionEnd(tokens, pairs, pos + 1, rangeEnd, false);
    inferred = parseTypeFromInit(file, tokens, pairs, pos + 1, rhsEnd);
  } else {
    typeResult = consumeTypeExpr(file, tokens, pairs, pos, rangeEnd);
    if (typeResult.end <= pos) return { declarations: [], next: index + 1 };
  }
  const type = inferred?.type ?? typeResult?.type ?? { kind: "other", file };
  const typeEnd = inferred?.end ?? typeResult?.end ?? pos + 1;
  const declarations = [];
  for (const name of names) {
    addDeclaration(declarations, file, fn, tokens, pairs, {
      name,
      type,
      declToken: index,
      typeEnd,
    });
  }
  return { declarations, next: Math.max(index, typeEnd - 1) };
}

function parseShortDeclaration(file, fn, tokens, pairs, index, rangeEnd) {
  const lhs = tokens[index - 1];
  if (!lhs || lhs.kind !== "ident" || lhs.value === "_" || tokens[index - 2]?.value === ".") {
    return { declarations: [], next: index };
  }
  const rhsStart = index + 1;
  const rhsEnd = expressionEnd(tokens, pairs, rhsStart, rangeEnd, true);
  const inferred = parseTypeFromInit(file, tokens, pairs, rhsStart, rhsEnd);
  const declarations = [];
  addDeclaration(declarations, file, fn, tokens, pairs, {
    name: lhs.value,
    type: inferred?.type ?? { kind: "other", file },
    declToken: index,
    typeEnd: rhsEnd,
    short: true,
    untyped: !inferred,
  });
  return { declarations, next: index };
}

function collectDeclarations(file, fn, ranges) {
  const tokens = file.tokens;
  const pairs = file.pairs;
  const declarations = [];
  const seenToken = new Set();
  for (const range of ranges) {
    for (let i = range.start; i < range.end; i++) {
      if (seenToken.has(i)) continue;
      const token = tokens[i];
      if (token.kind === "ident" && token.value === "var") {
        const parsed = parseVarDeclaration(file, fn, tokens, pairs, i, range.end);
        if (!parsed.declarations.length) continue;
        declarations.push(...parsed.declarations);
        seenToken.add(i);
        i = parsed.next;
      } else if (token.kind === "punct" && token.value === ":=") {
        const parsed = parseShortDeclaration(file, fn, tokens, pairs, i, range.end);
        declarations.push(...parsed.declarations);
      }
    }
  }
  return declarations;
}

function splitCallArgs(tokens, pairs, open, close) {
  const args = [];
  let argStart = open + 1;
  let pos = open + 1;
  while (pos < close) {
    const token = tokens[pos];
    if (
      token.kind === "punct" &&
      (token.value === "(" || token.value === "[" || token.value === "{")
    ) {
      if (pairs.has(pos)) {
        pos = pairs.get(pos) + 1;
        continue;
      }
    }
    if (token.kind === "punct" && token.value === ",") {
      if (argStart < pos)
        args.push({ tokens: tokens.slice(argStart, pos), start: argStart, end: pos });
      argStart = pos + 1;
    }
    pos++;
  }
  if (argStart < close)
    args.push({ tokens: tokens.slice(argStart, close), start: argStart, end: close });
  return args;
}

function isReceiverBoundary(candidate) {
  if (candidate.kind !== "punct") return false;
  return ["(", "[", "{", ",", ";", ":=", "=", ":", "+", "-", "*", "/"].includes(candidate.value);
}

function receiverTokensBeforeDot(tokens, pairs, dotIndex, rangeStart) {
  let pos = dotIndex - 1;
  let start = pos;
  while (pos >= rangeStart) {
    const candidate = tokens[pos];
    if (
      candidate.kind === "punct" &&
      (candidate.value === ")" || candidate.value === "]" || candidate.value === "}")
    ) {
      const open = pairs.get(pos);
      if (open === undefined || open < rangeStart) break;
      start = open;
      pos = open - 1;
      continue;
    }
    if (isReceiverBoundary(candidate)) break;
    if (candidate.kind === "ident" && CONTROL_KEYWORDS.has(candidate.value)) break;
    if (candidate.line < tokens[pos + 1]?.line) break;
    start = pos;
    pos--;
  }
  return tokens.slice(start, dotIndex);
}

function calleeChainBeforeParen(tokens, openParen) {
  const previous = tokens[openParen - 1];
  if (!previous || previous.kind !== "ident") return null;
  if (CONTROL_KEYWORDS.has(previous.value)) return null;
  if (tokens[openParen - 2]?.kind === "ident" && tokens[openParen - 2].value === "func")
    return null;
  let chain = [previous.value];
  let cursor = openParen - 2;
  while (tokens[cursor]?.value === "." && tokens[cursor - 1]?.kind === "ident") {
    chain.unshift(tokens[cursor - 1].value);
    cursor -= 2;
  }
  if (tokens[cursor]?.value === "func") return null;
  return { chain, cursor };
}

function buildCallAt(file, range, openParen, closeParen) {
  const tokens = file.tokens;
  const pairs = file.pairs;
  const callee = calleeChainBeforeParen(tokens, openParen);
  if (!callee) return null;
  const dotIndex = tokens[openParen - 2]?.value === "." ? openParen - 2 : null;
  const receiverTokens =
    dotIndex === null ? [] : receiverTokensBeforeDot(tokens, pairs, dotIndex, range.start);
  const { chain, cursor } = callee;
  return {
    file,
    openParen,
    closeParen,
    startToken: cursor + 1,
    chain,
    name: chain[chain.length - 1],
    qualifier: chain.length > 1 ? chain[chain.length - 2] : null,
    receiverTokens,
    args: splitCallArgs(tokens, pairs, openParen, closeParen),
  };
}

function findCallsInRanges(file, ranges) {
  const tokens = file.tokens;
  const pairs = file.pairs;
  const calls = [];
  const seenOpen = new Set();
  for (const range of ranges) {
    for (let i = range.start; i < range.end; i++) {
      if (tokens[i].kind !== "punct" || tokens[i].value !== "(" || !pairs.has(i)) continue;
      if (seenOpen.has(i)) continue;
      const close = pairs.get(i);
      if (close >= range.end) continue;
      seenOpen.add(i);
      const call = buildCallAt(file, range, i, close);
      if (call) calls.push(call);
    }
  }
  calls.sort((a, b) => a.openParen - b.openParen);
  return calls;
}

function containsTainted(tokens, tainted) {
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i];
    if (token.kind !== "ident" || !tainted.has(token.value)) continue;
    if (tokens[i - 1]?.value === ".") continue;
    return true;
  }
  return false;
}

function taintAssignmentAt(file, range, index) {
  const tokens = file.tokens;
  const pairs = file.pairs;
  const token = tokens[index];
  const isShort = token.kind === "punct" && token.value === ":=";
  const isAssign = token.kind === "punct" && token.value === "=";
  if (!isShort && !isAssign) return null;
  const lhs = tokens[index - 1];
  if (!lhs || lhs.kind !== "ident" || lhs.value === "_" || tokens[index - 2]?.value === ".")
    return null;
  if (isAssign && tokens[index + 1]?.value === "=") return null;
  const rhsStart = index + 1;
  const rhsEnd = expressionEnd(tokens, pairs, rhsStart, range.end, false);
  const scopeStart = enclosingBrace(tokens, pairs, file.parents, index);
  return {
    pos: index,
    name: lhs.value,
    rhsTokens: tokens.slice(rhsStart, rhsEnd),
    scopeStart,
    scopeEnd: scopeStart === -1 ? range.end : pairs.get(scopeStart),
  };
}

function collectTaintAssignments(file, ranges) {
  const assignments = [];
  const seen = new Set();
  for (const range of ranges) {
    for (let i = range.start; i < range.end; i++) {
      if (seen.has(i)) continue;
      const assignment = taintAssignmentAt(file, range, i);
      if (!assignment) continue;
      assignments.push(assignment);
      seen.add(i);
    }
  }
  assignments.sort((a, b) => a.pos - b.pos);
  return assignments;
}

function isRawDerivedRhs(tokens, tainted) {
  if (!containsTainted(tokens, tainted)) return false;
  const allowedCalls = new Set([
    "string",
    "byte",
    "NewReader",
    "NewDecoder",
    "NewBuffer",
    "RawMessage",
  ]);
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i];
    if (token.kind !== "ident") continue;
    if (tokens[i + 1]?.value !== "(") continue;
    if (tokens[i - 1]?.value === ".") {
      const method = token.value;
      if (method !== "NewReader" && method !== "NewDecoder" && method !== "NewBuffer") return false;
      continue;
    }
    if (!allowedCalls.has(token.value)) return false;
  }
  return true;
}

function taintedBefore(assignments, initial, pos, scopeContainIndex) {
  const tainted = new Set(initial);
  for (const assignment of assignments) {
    if (assignment.pos >= pos) break;
    if (
      scopeContainIndex !== undefined &&
      !(assignment.scopeStart <= scopeContainIndex && scopeContainIndex <= assignment.scopeEnd)
    ) {
      continue;
    }
    if (isRawDerivedRhs(assignment.rhsTokens, tainted)) tainted.add(assignment.name);
  }
  return tainted;
}

function parseAddressTarget(tokens) {
  let pos = 0;
  while (pos < tokens.length && tokens[pos].value === "(") pos++;
  if (tokens[pos]?.value === "&") pos++;
  if (tokens[pos]?.kind === "ident" && tokens[pos + 1]?.value === undefined)
    return tokens[pos].value;
  if (tokens[pos]?.kind === "ident" && pos + 1 === tokens.length) return tokens[pos].value;
  return null;
}

function isJsonQualifier(file, qualifier) {
  if (!qualifier) return false;
  if (qualifier === "json") {
    const mapped = file.importAliases.get("json");
    return !mapped || mapped.path === "encoding/json";
  }
  const mapped = file.importAliases.get(qualifier);
  return Boolean(mapped && mapped.path === "encoding/json");
}

function isRawMessageType(typeRef) {
  if (!typeRef) return false;
  const text = typeRef.text ?? "";
  return text === "json.RawMessage" || text.endsWith(".RawMessage") || text === "RawMessage";
}

function receiverIsTainted(call, tainted) {
  const receiver = call.receiverTokens;
  if (!receiver || receiver.length === 0) return false;
  if (receiver.length === 1 && receiver[0].kind === "ident") return tainted.has(receiver[0].value);
  if (containsTainted(receiver, tainted)) return true;
  return false;
}

function resolveTypeTextMatchesRaw(typeRef) {
  if (!typeRef) return false;
  const text = typeRef.text ?? "";
  return text.includes("RawMessage");
}

function chooseDeclaration(declarations, name, tokenIndex) {
  let best = null;
  for (const decl of declarations) {
    if (decl.name !== name) continue;
    if (decl.declToken >= tokenIndex) continue;
    if (decl.scopeStart !== -1 && (tokenIndex < decl.scopeStart || tokenIndex > decl.scopeEnd))
      continue;
    if (!best || decl.declToken > best.declToken) best = decl;
  }
  return best;
}

function packageFunction(project, packageKey, name) {
  const pkg = project.packages.get(packageKey);
  return pkg?.funcs.find((fn) => fn.name === name) ?? null;
}

function importedFunction(project, file, qualifier, name) {
  const imported = file.importAliases.get(qualifier);
  if (!imported || imported.packageKey === null) return null;
  return packageFunction(project, imported.packageKey, name);
}

function methodInPackage(project, file, callerFunc, name) {
  const pkg = project.packages.get(file.packageKey);
  if (!pkg) return null;
  const methods = pkg.funcs.filter((fn) => fn.name === name);
  if (methods.length <= 1) return methods[0] ?? null;
  const matching = methods.find(
    (fn) => callerFunc?.receiverType && fn.receiverType === callerFunc.receiverType,
  );
  return matching ?? methods[0];
}

function resolveMethodOrFunc(project, file, callerFunc, call) {
  const chain = call.chain;
  if (chain.length === 1) return packageFunction(project, file.packageKey, chain[0]);
  if (chain.length === 2) {
    const imported = importedFunction(project, file, chain[0], chain[1]);
    if (imported) return imported;
    if (callerFunc && file.importAliases.has(chain[0])) return null;
    if (chain[0] === "json" || isJsonQualifier(file, chain[0])) return null;
    return methodInPackage(project, file, callerFunc, chain[1]);
  }
  if (file.importAliases.has(chain[0]))
    return importedFunction(project, file, chain[0], chain.at(-1));
  return methodInPackage(project, file, callerFunc, chain.at(-1));
}

function restrictRangesForFunction(project, fn, messageKey) {
  const clauses = project.clausesByLabel.get(messageKey) ?? [];
  const matching = clauses.filter((clause) => clause.func === fn);
  if (!matching.length) return [{ start: fn.bodyStart + 1, end: fn.bodyEnd }];
  const ranges = [];
  for (const clause of matching) {
    if (clause.prefixRanges) ranges.push(...clause.prefixRanges);
    else if (clause.prefixEnd > clause.prefixStart)
      ranges.push({ start: clause.prefixStart, end: clause.prefixEnd });
    if (clause.bodyEnd > clause.bodyStart)
      ranges.push({ start: clause.bodyStart, end: clause.bodyEnd });
  }
  return mergeRanges(ranges);
}

function mergeRanges(ranges) {
  if (!ranges.length) return [];
  const sorted = [...ranges].sort((a, b) => a.start - b.start || a.end - b.end);
  const merged = [sorted[0]];
  for (let i = 1; i < sorted.length; i++) {
    const current = sorted[i];
    const last = merged[merged.length - 1];
    if (current.start <= last.end) last.end = Math.max(last.end, current.end);
    else merged.push({ ...current });
  }
  return merged;
}

function addTarget(state, target) {
  target.id = state.targets.length;
  state.targets.push(target);
  return target;
}

function contextSignature(fn, key, ranges, taintedParamNames, paramStringValues, paramDecls) {
  const strings = [...paramStringValues.entries()]
    .map(([name, values]) => `${name}=${[...values].sort().join(",")}`)
    .sort()
    .join(";");
  const decls = [...paramDecls.entries()]
    .map(([name, entry]) => `${name}=${entry.callerContext.func.id}:${entry.decl.declToken}`)
    .sort()
    .join(";");
  const rangeKey = ranges.map((range) => `${range.start}-${range.end}`).join(",");
  return `${fn.id}|${key}|${[...taintedParamNames].sort().join(",")}|${rangeKey}|${strings}|${decls}`;
}

function findUnmarshalTargetForCall(file, call, tainted) {
  if (call.name === "Unmarshal" && isJsonQualifier(file, call.qualifier) && call.args.length >= 2) {
    if (!containsTainted(call.args[0].tokens, tainted)) return null;
    return parseAddressTarget(call.args[1].tokens);
  }
  if (call.name === "Decode" && call.args.length >= 1 && receiverIsTainted(call, tainted)) {
    return parseAddressTarget(call.args[0].tokens);
  }
  return null;
}

function recordUnmarshalTarget(project, state, context, call, declarations, name) {
  let declaration = chooseDeclaration(declarations, name, call.openParen);
  let outParam = null;
  if (!declaration && context.paramDecls.has(name)) {
    outParam = context.paramDecls.get(name);
    declaration = outParam.decl;
  }
  if (!declaration) return;
  const resolved = structFieldsForType(project, declaration.type);
  if (!resolved) return;
  const targetFunc = outParam ? outParam.callerContext.func : context.func;
  const targetFile = outParam ? outParam.callerContext.file : context.file;
  const targetVarName = outParam ? outParam.callerVarName : name;
  const existing = state.targets.find(
    (target) =>
      target.decl === declaration &&
      target.func === targetFunc &&
      target.varName === targetVarName &&
      target.kind === resolved.kind,
  );
  let target = existing;
  if (!target) {
    target = addTarget(state, {
      kind: resolved.kind,
      varName: targetVarName,
      decl: declaration,
      func: targetFunc,
      file: targetFile,
      fields: resolved.kind === "struct" ? resolved.fields : null,
      typeName: resolved.typeName ?? null,
      typePackageKey: resolved.typePackageKey ?? null,
      contexts: [],
    });
  }
  if (outParam) target.contexts.push({ context: outParam.callerContext, varName: targetVarName });
  target.contexts.push({ context, varName: name });
  target.parseToken = target.parseToken ?? call.openParen;
}

function argIdentifierName(argTokens) {
  if (argTokens[0]?.value === "&" && argTokens.length === 2 && argTokens[1].kind === "ident") {
    return argTokens[1].value;
  }
  if (argTokens.length === 1 && argTokens[0].kind === "ident") return argTokens[0].value;
  return null;
}

function buildCalleeFlow(project, context, call, callee, tainted, declarations) {
  const flow = { tainted: new Set(), strings: new Map(), decls: new Map() };
  for (let i = 0; i < callee.params.length && i < call.args.length; i++) {
    const param = callee.params[i];
    if (!param.name) continue;
    const argTokens = call.args[i].tokens;
    if (containsTainted(argTokens, tainted)) flow.tainted.add(param.name);
    if (argTokens.length === 1 && argTokens[0].kind === "string") {
      flow.strings.set(param.name, new Set([argTokens[0].value]));
    } else if (argTokens.length === 1 && argTokens[0].kind === "ident") {
      const values = context.paramStringValues.get(argTokens[0].value);
      if (values) flow.strings.set(param.name, new Set(values));
    }
    const argName = argIdentifierName(argTokens);
    if (!argName) continue;
    const argDecl = chooseDeclaration(declarations, argName, call.openParen);
    if (argDecl) {
      flow.decls.set(param.name, { decl: argDecl, callerContext: context, callerVarName: argName });
    }
  }
  return flow;
}

function generatedDecodeCallAt(context, index, rangeEnd) {
  const tokens = context.file.tokens;
  if (tokens[index]?.kind !== "ident") return null;
  const qualifier = tokens[index].value;
  const imported = context.file.importAliases.get(qualifier);
  if (!imported || !imported.path.endsWith("/protocoldto")) return null;
  if (tokens[index + 1]?.value !== ".") return null;
  const decodeName = tokens[index + 2]?.value;
  if (decodeName !== "DecodeProtocolRequest" && decodeName !== "DecodeProtocolMessage") return null;
  if (tokens[index + 3]?.value !== "[" || !context.file.pairs.has(index + 3)) return null;
  const closeBracket = context.file.pairs.get(index + 3);
  if (closeBracket >= rangeEnd) return null;
  let typeName = null;
  for (let pos = index + 4; pos < closeBracket; pos++) {
    if (tokens[pos].kind === "ident") typeName = tokens[pos].value;
  }
  if (!typeName) return null;
  return { packageKey: imported.packageKey, typeName };
}

function assignmentBeforeOnLine(tokens, index) {
  for (let pos = index - 1; pos >= 0 && tokens[pos].line === tokens[index].line; pos--) {
    if (tokens[pos].value === ":=" || tokens[pos].value === "=") return pos;
    if (tokens[pos].value === ";" || tokens[pos].value === "{") return -1;
  }
  return -1;
}

function decodedVariableName(tokens, opIndex) {
  const lhs = tokens[opIndex - 1];
  if (lhs?.kind !== "ident" || lhs.value === "_") return null;
  if (tokens[opIndex - 2]?.value === "," && tokens[opIndex - 3]?.kind === "ident") {
    return tokens[opIndex - 3].value;
  }
  return lhs.value;
}

function parseGeneratedDecodeAt(context, index, rangeEnd) {
  const call = generatedDecodeCallAt(context, index, rangeEnd);
  if (!call) return null;
  const tokens = context.file.tokens;
  const opIndex = assignmentBeforeOnLine(tokens, index);
  if (opIndex < 0) return null;
  const varName = decodedVariableName(tokens, opIndex);
  if (!varName) return null;
  return { ...call, varName, tokenIndex: index };
}

// Reuse the parity lexer so comments, string contents and reads of a different
// handler's same-named variable cannot satisfy the production wiring check.
export function generatedRequestDecoders(source) {
  if (!source.includes("DecodeProtocol")) return [];
  const file = createGoProjectFromSource(source).files.get("<memory>");
  const { tokens, pairs } = file;
  const results = [];
  for (const fn of file.funcs) {
    const ranges = [{ start: fn.bodyStart + 1, end: fn.bodyEnd }];
    const declarations = collectDeclarations(file, fn, ranges);
    for (let i = fn.bodyStart + 1; i < fn.bodyEnd; i++) {
      const call = parseGeneratedDecodeAt({ file }, i, fn.bodyEnd);
      if (!call || call.varName === "_") continue;
      const open = pairs.get(i + 3) + 1;
      const message = tokens[open + 1];
      if (message?.kind !== "string" || !pairs.has(open)) continue;
      const { scopeEnd } = declarationScope(file, fn, tokens, pairs, i);
      let consumed = false;
      for (let pos = pairs.get(open) + 1; pos < scopeEnd; pos++) {
        if (tokens[pos].kind !== "ident" || tokens[pos].value !== call.varName) continue;
        if (tokens[pos - 1]?.value === "." || tokens[pos + 1]?.value !== ".") continue;
        const local = chooseDeclaration(declarations, call.varName, pos);
        if (local && local.declToken > i) continue;
        if (selectorUsageState(file, pos + 1, pos + 2) === "read") {
          consumed = true;
          break;
        }
      }
      results.push({ messageKey: message.value, dtoType: call.typeName, consumed });
    }
  }
  return results;
}

function recordGeneratedDecodeTarget(project, state, context, decoded) {
  if (!decoded.packageKey) return;
  const pkg = project.packages.get(decoded.packageKey);
  const def = pkg?.types.get(decoded.typeName);
  if (!def) return;
  const resolved = structFieldsForType(project, def.type);
  if (!resolved || resolved.kind !== "struct") return;
  const existing = state.targets.find(
    (target) =>
      target.generated &&
      target.func === context.func &&
      target.varName === decoded.varName &&
      target.typeName === decoded.typeName,
  );
  if (existing) {
    existing.contexts.push({ context, varName: decoded.varName });
    return;
  }
  const target = addTarget(state, {
    kind: "struct",
    varName: decoded.varName,
    func: context.func,
    file: context.file,
    fields: resolved.fields,
    typeName: decoded.typeName,
    typePackageKey: resolved.typePackageKey ?? decoded.packageKey,
    contexts: [{ context, varName: decoded.varName }],
    generated: true,
    parseToken: decoded.tokenIndex,
  });
  target.usedJsonFields = new Set(["type", "requestId"]);
}

function analyzeInboundContext(project, state, options) {
  const {
    fn,
    ranges,
    taintedParamNames,
    paramStringValues = new Map(),
    paramDecls = new Map(),
    messageKey,
    origin,
  } = options;
  const signature = contextSignature(
    fn,
    messageKey,
    ranges,
    taintedParamNames,
    paramStringValues,
    paramDecls,
  );
  if (state.seenContexts.has(signature)) return;
  state.seenContexts.add(signature);
  const context = {
    func: fn,
    file: fn.file,
    ranges,
    taintedParamNames: new Set(taintedParamNames),
    paramStringValues,
    paramDecls,
    origin,
  };
  state.contexts.push(context);
  const declarations = collectDeclarations(fn.file, fn, ranges);
  context.declarations = declarations;
  for (const range of ranges) {
    for (let index = range.start; index < range.end; index++) {
      const decoded = parseGeneratedDecodeAt(context, index, range.end);
      if (decoded) recordGeneratedDecodeTarget(project, state, context, decoded);
    }
  }
  const calls = findCallsInRanges(fn.file, ranges);
  const assignments = collectTaintAssignments(fn.file, ranges);
  for (const call of calls) {
    const tainted = taintedBefore(assignments, context.taintedParamNames, call.openParen);
    const targetName = findUnmarshalTargetForCall(fn.file, call, tainted);
    if (targetName) recordUnmarshalTarget(project, state, context, call, declarations, targetName);
    const callee = resolveMethodOrFunc(project, fn.file, fn, call);
    if (!callee) continue;
    const flow = buildCalleeFlow(project, context, call, callee, tainted, declarations);
    if (flow.tainted.size === 0) continue;
    analyzeInboundContext(project, state, {
      fn: callee,
      ranges: restrictRangesForFunction(project, callee, messageKey),
      taintedParamNames: flow.tainted,
      paramStringValues: flow.strings,
      paramDecls: flow.decls,
      messageKey,
      origin: { kind: "raw-call", caller: context, call },
    });
  }
}

function entryTaintedParams(fn) {
  return new Set(
    fn.params
      .filter(
        (param) =>
          param.name &&
          (isRawMessageType(param.typeRef) || resolveTypeTextMatchesRaw(param.typeRef)),
      )
      .map((param) => param.name),
  );
}

function clauseRanges(clause) {
  const ranges = [];
  if (clause.prefixRanges) ranges.push(...clause.prefixRanges);
  else if (clause.prefixEnd > clause.prefixStart)
    ranges.push({ start: clause.prefixStart, end: clause.prefixEnd });
  if (clause.bodyEnd > clause.bodyStart)
    ranges.push({ start: clause.bodyStart, end: clause.bodyEnd });
  return mergeRanges(ranges);
}

function parsedFieldsForTargets(targets) {
  for (const target of targets) {
    target.usedJsonFields = target.usedJsonFields ?? new Set();
    target.allJsonFields = target.allJsonFields ?? new Set();
    if (target.kind === "struct" && target.fields) {
      for (const field of target.fields.values()) {
        if (field.jsonName) target.allJsonFields.add(field.jsonName);
      }
    } else if (target.kind === "map") {
      for (const key of target.usedKeys ?? []) target.allJsonFields.add(key);
    }
  }
  return new Set(targets.flatMap((target) => [...target.allJsonFields]));
}

function analyzeMessage(project, analyzer, messageKey) {
  if (analyzer.cache.has(messageKey)) return analyzer.cache.get(messageKey);
  const clauses = project.clausesByLabel.get(messageKey) ?? [];
  const state = {
    contexts: [],
    targets: [],
    seenContexts: new Set(),
  };
  for (const clause of clauses) {
    analyzeInboundContext(project, state, {
      fn: clause.func,
      ranges: clauseRanges(clause),
      taintedParamNames: entryTaintedParams(clause.func),
      messageKey,
      origin: { kind: "entry", clause },
    });
  }
  resolveUsage(project, messageKey, state.targets, state.contexts);
  const result = {
    contexts: state.contexts,
    targets: state.targets,
    parsedFields: parsedFieldsForTargets(state.targets),
  };
  analyzer.cache.set(messageKey, result);
  return result;
}

function canEndGoStatement(token) {
  if (!token) return false;
  if (token.kind === "ident") {
    return !CONTROL_KEYWORDS.has(token.value) || token.value === "return";
  }
  if (token.kind === "string" || token.kind === "number" || token.kind === "rune") return true;
  return token.kind === "punct" && [")", "]", "}", "++", "--"].includes(token.value);
}

function assignmentBefore(file, tokenIndex) {
  const tokens = file.tokens;
  for (let i = tokenIndex - 1; i >= 0; i--) {
    const token = tokens[i];
    if (tokens[i + 1] && token.line < tokens[i + 1].line && canEndGoStatement(token)) {
      return -1;
    }
    if (token.kind === "punct" && token.value === ";") return -1;
    if (token.kind === "punct" && (token.value === "=" || token.value === ":=")) return i;
  }
  return -1;
}

function assignmentLhsIsBlank(tokens, opIndex) {
  let pos = opIndex - 1;
  if (tokens[pos]?.value !== "_") return false;
  while (pos >= 0) {
    if (tokens[pos]?.value === "_") {
      pos--;
      if (tokens[pos]?.value === ",") {
        pos--;
        continue;
      }
      if (tokens[pos]?.value === "var") return true;
      const previous = tokens[pos];
      if (!previous) return true;
      if (previous.kind === "punct" && ["{", "}", ";"].includes(previous.value)) return true;
      if (previous.line < tokens[opIndex].line) return true;
      if (previous.kind === "punct" && (previous.value === "=" || previous.value === ":="))
        return true;
      return false;
    }
    return false;
  }
  return true;
}

function insideCallArgument(tokens, pairs, start, end) {
  for (let i = start + 1; i < end; i++) {
    if (tokens[i].value !== "(") continue;
    const close = pairs.get(i);
    if (close === undefined || close <= end) continue;
    const callee = tokens[i - 1];
    if (callee?.kind === "ident" && !CONTROL_KEYWORDS.has(callee.value)) return true;
    if (callee?.value === ")" || callee?.value === "]") return true;
  }
  return false;
}

function selectorUsageState(file, dotIndex, fieldEndIndex) {
  const tokens = file.tokens;
  const next = tokens[fieldEndIndex + 1];
  if (next && next.kind === "punct" && next.value === "=") return "overwrite";
  const opIndex = assignmentBefore(file, dotIndex);
  if (opIndex !== -1 && assignmentLhsIsBlank(tokens, opIndex)) {
    if (!insideCallArgument(tokens, file.pairs, opIndex, dotIndex)) return "blank";
  }
  if (opIndex !== -1 && tokens[opIndex].value === "=" && dotIndex > opIndex) {
    const segment = tokens.slice(opIndex + 1, dotIndex);
    if (segment.length === 0) return "overwrite";
  }
  return "read";
}

function resolveBoundMethod(project, target, methodName) {
  if (!target.typePackageKey || !target.typeName) return null;
  const pkg = project.packages.get(target.typePackageKey);
  if (!pkg) return null;
  const candidates = pkg.funcs.filter(
    (fn) => fn.name === methodName && (!fn.receiverType || fn.receiverType === target.typeName),
  );
  return candidates.length ? candidates[0] : null;
}

function usageBinding(target, context, varName, extra = {}) {
  return {
    target,
    file: context.file,
    func: context.func,
    ranges: context.ranges,
    varNames: new Set([varName]),
    paramStringValues: context.paramStringValues ?? new Map(),
    ...extra,
  };
}

function usageBindingKey(binding) {
  const names = [...binding.varNames].sort().join(",");
  const ranges = binding.ranges.map((range) => `${range.start}-${range.end}`).join(",");
  const dead = [...(binding.initialDeadFields ?? [])].sort().join(",");
  const decls = [...(binding.initialDeclKeys ?? [])].sort().join(",");
  return `${binding.target.id}|${binding.func.id}|${names}|${ranges}|${dead}|${decls}`;
}

function targetFieldByGoName(target) {
  const map = new Map();
  if (target.kind !== "struct" || !target.fields) return map;
  for (const field of target.fields.values()) {
    if (field.goName) map.set(field.goName, field.jsonName);
  }
  return map;
}

function declarationKey(decl) {
  return `${decl.file.path}:${decl.declToken}:${decl.name}`;
}

function prepareBindingState(binding) {
  if (binding.analysisState) return binding.analysisState;
  const targetDeclKeys = new Set(binding.initialDeclKeys ?? []);
  if (binding.target.decl) targetDeclKeys.add(declarationKey(binding.target.decl));
  binding.analysisState = {
    declarations: collectDeclarations(binding.file, binding.func, binding.ranges),
    initialNames: new Set(binding.varNames),
    targetDeclKeys,
    aliasDeclKeys: new Set(),
    initialDeadFields: new Set(binding.initialDeadFields ?? []),
    firstWrites: new Map(),
    deadKeys: new Set(),
  };
  return binding.analysisState;
}

function nameResolvesToTarget(binding, name, tokenIndex) {
  const state = prepareBindingState(binding);
  const decl = chooseDeclaration(state.declarations, name, tokenIndex);
  if (decl) {
    const key = declarationKey(decl);
    return state.targetDeclKeys.has(key) || state.aliasDeclKeys.has(key);
  }
  return state.initialNames.has(name);
}

function rhsIsTargetAlias(binding, rhsTokens, lookupToken) {
  let nameToken = null;
  if (rhsTokens.length === 1 && rhsTokens[0].kind === "ident") nameToken = rhsTokens[0];
  else if (rhsTokens.length === 2 && rhsTokens[0].value === "&" && rhsTokens[1].kind === "ident") {
    nameToken = rhsTokens[1];
  }
  if (!nameToken) return false;
  return nameResolvesToTarget(binding, nameToken.value, lookupToken);
}

function recordAliasDeclaration(binding, name, declToken, rhsTokens, lookupToken) {
  if (name === "_" || !rhsIsTargetAlias(binding, rhsTokens, lookupToken)) return;
  const state = prepareBindingState(binding);
  const decl = state.declarations.find(
    (entry) => entry.name === name && entry.declToken === declToken,
  );
  if (decl) state.aliasDeclKeys.add(declarationKey(decl));
}

function trimmedRhsTokens(binding, rhsStart, rangeEnd) {
  const tokens = binding.file.tokens;
  const end = expressionEnd(tokens, binding.file.pairs, rhsStart, rangeEnd, true);
  let stop = end;
  while (stop > rhsStart && tokens[stop - 1].value === "}") stop--;
  return tokens.slice(rhsStart, stop);
}

function shortAliasAt(binding, index, rangeEnd) {
  const tokens = binding.file.tokens;
  const lhs = tokens[index - 1];
  if (!lhs || lhs.kind !== "ident" || lhs.value === "_" || tokens[index - 2]?.value === ".") return;
  const rhsTokens = trimmedRhsTokens(binding, index + 1, rangeEnd);
  recordAliasDeclaration(binding, lhs.value, index, rhsTokens, index);
}

function varAliasAt(binding, index, rangeEnd) {
  const tokens = binding.file.tokens;
  const nameToken = tokens[index + 1];
  if (!nameToken || nameToken.kind !== "ident" || nameToken.value === "_") return;
  if (tokens[index + 2]?.value === ",") return;
  for (let pos = index + 2; pos < rangeEnd; pos++) {
    const token = tokens[pos];
    if (token.value === "=") {
      const rhsTokens = trimmedRhsTokens(binding, pos + 1, rangeEnd);
      recordAliasDeclaration(binding, nameToken.value, index, rhsTokens, index);
      return;
    }
    if (token.value === ";" || token.value === "{" || token.value === "}") return;
    if (token.line > tokens[pos - 1].endLine) return;
    if (
      token.kind === "punct" &&
      (token.value === "(" || token.value === "[") &&
      binding.file.pairs.has(pos)
    ) {
      pos = binding.file.pairs.get(pos);
    }
  }
}

function enqueueMethodUsage(project, messageKey, worklist, target, methodName) {
  const method = resolveBoundMethod(project, target, methodName);
  if (!method?.receiverName) return;
  worklist.push({
    target,
    file: method.file,
    func: method,
    ranges: restrictRangesForFunction(project, method, messageKey),
    varNames: new Set([method.receiverName]),
    paramStringValues: new Map(),
  });
}

function selectorBaseName(binding, tokens, fieldIndex) {
  const dot = fieldIndex - 1;
  if (tokens[dot]?.value !== ".") return null;
  const base = tokens[dot - 1];
  if (base?.kind !== "ident") return null;
  if (tokens[dot - 2]?.value === ".") return null;
  if (!nameResolvesToTarget(binding, base.value, dot - 1)) return null;
  return { dot, name: base.value };
}

function mapKeyTokens(binding, tokens, index, closeBracket) {
  const keyTokens = tokens.slice(index + 2, closeBracket);
  if (keyTokens.length === 1 && keyTokens[0].kind === "string") return [keyTokens[0].value];
  if (keyTokens.length !== 1 || keyTokens[0].kind !== "ident") return [];
  return [...(binding.paramStringValues?.get(keyTokens[0].value) ?? [])];
}

function processMapKeyRead(binding, tokens, pairs, index, target) {
  if (tokens[index - 1]?.value === "." || tokens[index + 1]?.value !== "[") return;
  const closeBracket = pairs.get(index + 1);
  if (closeBracket === undefined) return;
  const state = selectorUsageState(binding.file, index, closeBracket);
  if (state === "blank") return;
  const keys = mapKeyTokens(binding, tokens, index, closeBracket);
  if (state === "overwrite") {
    for (const key of keys) binding.analysisState.deadKeys.add(key);
    return;
  }
  for (const key of keys) {
    if (!binding.analysisState.deadKeys.has(key)) target.usedKeys.add(key);
  }
}

function isFieldDeadAt(binding, jsonName, tokenIndex) {
  const state = prepareBindingState(binding);
  if (state.initialDeadFields.has(jsonName)) return true;
  const writePos = state.firstWrites.get(jsonName);
  return writePos !== undefined && writePos < tokenIndex;
}

function fieldWriteEnd(binding, fieldIndex) {
  const tokens = binding.file.tokens;
  if (tokens[fieldIndex + 1]?.value !== "=") return fieldIndex;
  return expressionEnd(tokens, binding.file.pairs, fieldIndex + 2, tokens.length, false);
}

function processStructSelector(
  project,
  messageKey,
  worklist,
  binding,
  index,
  target,
  fieldByGoName,
) {
  const tokens = binding.file.tokens;
  const name = tokens[index].value;
  const base = selectorBaseName(binding, tokens, index);
  if (!base) return;
  if (fieldByGoName.has(name)) {
    const jsonName = fieldByGoName.get(name);
    const state = selectorUsageState(binding.file, base.dot, index);
    if (state === "read") {
      if (!isFieldDeadAt(binding, jsonName, index)) target.usedJsonFields.add(jsonName);
    } else if (state === "overwrite") {
      const analysis = prepareBindingState(binding);
      if (!analysis.firstWrites.has(jsonName)) {
        analysis.firstWrites.set(jsonName, fieldWriteEnd(binding, index));
      }
    }
    return;
  }
  if (target.typeName) enqueueMethodUsage(project, messageKey, worklist, target, name);
}

function processBindingToken(
  project,
  messageKey,
  worklist,
  binding,
  index,
  fieldByGoName,
  rangeEnd,
) {
  const tokens = binding.file.tokens;
  const token = tokens[index];
  if (token.kind === "punct" && token.value === ":=") {
    shortAliasAt(binding, index, rangeEnd);
    return;
  }
  if (token.kind === "ident" && token.value === "var") {
    varAliasAt(binding, index, rangeEnd);
    return;
  }
  if (token.kind !== "ident") return;
  if (binding.target.kind === "struct") {
    processStructSelector(
      project,
      messageKey,
      worklist,
      binding,
      index,
      binding.target,
      fieldByGoName,
    );
    return;
  }
  if (binding.target.kind === "map" && nameResolvesToTarget(binding, token.value, index)) {
    processMapKeyRead(binding, tokens, binding.file.pairs, index, binding.target);
  }
}

function passedWholeArgIndices(call, binding) {
  const indices = [];
  for (let argIndex = 0; argIndex < call.args.length; argIndex++) {
    const arg = call.args[argIndex];
    let argTokens = arg.tokens;
    let offset = 0;
    if (argTokens[0]?.value === "&") {
      argTokens = argTokens.slice(1);
      offset = 1;
    }
    if (
      argTokens.length === 1 &&
      argTokens[0].kind === "ident" &&
      nameResolvesToTarget(binding, argTokens[0].value, arg.start + offset)
    ) {
      indices.push(argIndex);
    }
  }
  return indices;
}

function isDecodeCall(file, call) {
  if (call.name === "Unmarshal" && isJsonQualifier(file, call.qualifier)) return true;
  return call.name === "Decode";
}

function deadFieldsAtCall(binding, call) {
  const dead = new Set();
  for (const field of binding.target.fields?.values() ?? []) {
    if (field.jsonName && isFieldDeadAt(binding, field.jsonName, call.openParen)) {
      dead.add(field.jsonName);
    }
  }
  return dead;
}

function followWholePass(project, messageKey, worklist, binding, call) {
  if (isDecodeCall(binding.file, call)) return;
  const passedIndices = passedWholeArgIndices(call, binding);
  if (!passedIndices.length) return;
  const callee = resolveMethodOrFunc(project, binding.file, binding.func, call);
  if (!callee) {
    if (binding.target.kind === "map") binding.target.wholePassed = true;
    return;
  }
  const deadFields = deadFieldsAtCall(binding, call);
  for (const argIndex of passedIndices) {
    const param = callee.params[argIndex];
    if (!param?.name) continue;
    worklist.push({
      target: binding.target,
      file: callee.file,
      func: callee,
      ranges: restrictRangesForFunction(project, callee, messageKey),
      varNames: new Set([param.name]),
      paramStringValues: new Map(),
      initialDeadFields: deadFields,
    });
  }
}

function markReturnedBinding(binding, target) {
  const tokens = binding.file.tokens;
  for (const range of binding.ranges) {
    for (let i = range.start; i < range.end; i++) {
      if (tokens[i].kind !== "ident" || tokens[i].value !== "return") continue;
      let j = i + 1;
      while (
        j < range.end &&
        tokens[j].value !== ";" &&
        (j === i + 1 || tokens[j].line === tokens[j - 1].endLine)
      ) {
        if (
          tokens[j].kind === "ident" &&
          tokens[j - 1]?.value !== "." &&
          nameResolvesToTarget(binding, tokens[j].value, j)
        ) {
          target.returned = true;
        }
        j++;
      }
    }
  }
}

function processBinding(project, messageKey, worklist, binding) {
  const { target, file, ranges } = binding;
  prepareBindingState(binding);
  const fieldByGoName = targetFieldByGoName(target);
  target.usedJsonFields = target.usedJsonFields ?? new Set();
  target.usedKeys = target.usedKeys ?? new Set();
  for (const range of ranges) {
    for (let i = range.start; i < range.end; i++) {
      processBindingToken(project, messageKey, worklist, binding, i, fieldByGoName, range.end);
    }
  }
  for (const call of findCallsInRanges(file, ranges))
    followWholePass(project, messageKey, worklist, binding, call);
  markReturnedBinding(binding, target);
}

function returnedAssignmentBinding(target, context, call) {
  const tokens = context.file.tokens;
  const before = tokens[call.startToken - 1];
  if (!before || (before.value !== ":=" && before.value !== "=")) return null;
  let pos = call.startToken - 2;
  let leftmost = null;
  while (pos >= 0 && tokens[pos].kind === "ident") {
    leftmost = tokens[pos].value;
    if (tokens[pos - 1]?.value === ",") pos -= 2;
    else break;
  }
  if (!leftmost || leftmost === "_") return null;
  const decl = chooseDeclaration(context.declarations ?? [], leftmost, call.startToken);
  const extra = decl ? { initialDeclKeys: [declarationKey(decl)] } : {};
  return usageBinding(target, context, leftmost, extra);
}

function markDirectReturnedField(target, context, call) {
  const tokens = context.file.tokens;
  const after = tokens[call.closeParen + 1];
  const fieldToken = tokens[call.closeParen + 2];
  if (after?.value !== "." || fieldToken?.kind !== "ident") return;
  for (const field of target.fields?.values() ?? []) {
    if (field.goName === fieldToken.value) target.usedJsonFields?.add(field.jsonName);
  }
}

function propagateReturnedForCall(project, context, call, targets, worklist) {
  const callee = resolveMethodOrFunc(project, context.file, context.func, call);
  if (!callee) return;
  for (const target of targets) {
    if (callee !== target.func) continue;
    const binding = returnedAssignmentBinding(target, context, call);
    if (binding) worklist.push(binding);
    markDirectReturnedField(target, context, call);
  }
}

function propagateReturnedTargets(project, targets, contexts, worklist) {
  const returned = targets.filter((target) => target.returned);
  if (!returned.length) return false;
  for (const context of contexts) {
    for (const call of findCallsInRanges(context.file, context.ranges)) {
      propagateReturnedForCall(project, context, call, returned, worklist);
    }
  }
  return true;
}

function resolveUsage(project, messageKey, targets, contexts) {
  if (!targets.length) return;
  const worklist = [];
  for (const target of targets) {
    for (const entry of target.contexts) {
      const context = entry.context ?? entry;
      const varName = entry.varName ?? target.varName;
      worklist.push(usageBinding(target, context, varName));
    }
  }
  const seenBindings = new Set();
  let returnPassDone = false;
  while (worklist.length || !returnPassDone) {
    if (!worklist.length) {
      returnPassDone = true;
      propagateReturnedTargets(project, targets, contexts, worklist);
      continue;
    }
    const binding = worklist.pop();
    const key = usageBindingKey(binding);
    if (seenBindings.has(key)) continue;
    seenBindings.add(key);
    processBinding(project, messageKey, worklist, binding);
  }
}

function fieldUsageEntries(analysis, allowedFields) {
  const entries = new Map();
  for (const target of analysis.targets) {
    if (target.kind === "struct" && target.fields) {
      for (const field of target.fields.values()) {
        if (!field.jsonName) continue;
        if (allowedFields && !allowedFields.has(field.jsonName)) continue;
        if (!entries.has(field.jsonName)) entries.set(field.jsonName, []);
        entries.get(field.jsonName).push({
          target,
          field,
          used: Boolean(target.usedJsonFields?.has(field.jsonName)),
        });
      }
    } else if (target.kind === "map") {
      for (const key of target.allJsonFields ?? []) {
        if (allowedFields && !allowedFields.has(key)) continue;
        if (!entries.has(key)) entries.set(key, []);
        entries.get(key).push({
          target,
          field: { jsonName: key, goName: key },
          used: Boolean(target.wholePassed || target.usedKeys?.has(key)),
        });
      }
    }
  }
  return entries;
}

function fieldUsagesFromTargets(analysis, allowedFields) {
  const entries = fieldUsageEntries(analysis, allowedFields);
  const rows = [];
  for (const [fieldName, fieldEntries] of entries) {
    if (fieldEntries.some((entry) => entry.used)) continue;
    const first = fieldEntries[0].field;
    rows.push({ field: fieldName, ident: first.goName });
  }
  rows.sort((a, b) => a.field.localeCompare(b.field) || a.ident.localeCompare(b.ident));
  return rows;
}

function analysisRanges(analysis) {
  const ranges = [];
  for (const context of analysis.contexts) {
    for (const range of context.ranges) ranges.push({ file: context.file, range });
  }
  return ranges;
}

function headerUsesField(header, goName) {
  for (let i = 0; i < header.length - 1; i++) {
    if (header[i].value === "." && header[i + 1].value === goName) return true;
  }
  return false;
}

function rangeSwitchesOnField(file, range, goName) {
  const tokens = file.tokens;
  for (let i = range.start; i < range.end; i++) {
    if (tokens[i].kind !== "ident" || tokens[i].value !== "switch") continue;
    let brace = i + 1;
    while (brace < range.end && tokens[brace].value !== "{" && tokens[brace].value !== ";") brace++;
    if (headerUsesField(tokens.slice(i, brace), goName)) return true;
  }
  return false;
}

function analysisSwitchesOnField(ranges, goName) {
  for (const entry of ranges) {
    if (rangeSwitchesOnField(entry.file, entry.range, goName)) return true;
  }
  return false;
}

function collectStringValues(ranges) {
  const values = new Set();
  for (const entry of ranges) {
    const tokens = entry.file.tokens;
    for (let i = entry.range.start; i < entry.range.end; i++) {
      if (tokens[i].kind === "string") values.add(tokens[i].value);
    }
  }
  return values;
}

function enumFieldTarget(analysis, fieldName) {
  for (const target of analysis.targets) {
    if (target.kind !== "struct" || !target.fields) continue;
    const field = target.fields.get(fieldName);
    if (field?.goName) return field;
  }
  return null;
}

function enumMissingForSchema(schema, analysis) {
  const missing = [];
  const ranges = analysisRanges(analysis);
  for (const enumField of schema.enumFields ?? []) {
    const field = enumFieldTarget(analysis, enumField.field);
    if (!field) continue;
    if (!analysisSwitchesOnField(ranges, field.goName)) continue;
    const values = collectStringValues(ranges);
    for (const value of enumField.values) {
      if (!values.has(value)) missing.push(`${enumField.field}=${value}`);
    }
  }
  return missing;
}

export function createInboundAnalyzer(project) {
  const analyzer = {
    project,
    cache: new Map(),
    handledLabels: project.handledLabels,
    analyze(messageKey) {
      return analyzeMessage(project, analyzer, messageKey);
    },
    auditInboundSchema(schema) {
      const analysis = this.analyze(schema.key);
      return {
        parsedFields: new Set(analysis.parsedFields),
        enumMissing: enumMissingForSchema(schema, analysis),
        analysis,
      };
    },
    auditIgnored(fieldUniverse, messageKeys) {
      const rows = [];
      const seen = new Set();
      if (messageKeys instanceof Map) {
        for (const [messageKey, allowedFields] of messageKeys) {
          const analysis = this.analyze(messageKey);
          for (const row of fieldUsagesFromTargets(analysis, allowedFields)) {
            const key = `${row.field}\u0000${row.ident}`;
            if (!seen.has(key)) {
              seen.add(key);
              rows.push(row);
            }
          }
        }
      } else {
        const keys = messageKeys ?? this.handledLabels;
        for (const messageKey of keys) {
          const analysis = this.analyze(messageKey);
          for (const row of fieldUsagesFromTargets(analysis, fieldUniverse)) {
            const key = `${row.field}\u0000${row.ident}`;
            if (!seen.has(key)) {
              seen.add(key);
              rows.push(row);
            }
          }
        }
      }
      rows.sort((a, b) => a.field.localeCompare(b.field) || a.ident.localeCompare(b.ident));
      return rows;
    },
    handlerScopeText(messageKey) {
      const analysis = this.analyze(messageKey);
      const slices = [];
      for (const context of analysis.contexts) {
        for (const range of context.ranges) {
          const start = context.file.tokens[range.start]?.start;
          const endToken = context.file.tokens[range.end - 1];
          if (start === undefined || !endToken) continue;
          slices.push(context.file.source.slice(start, endToken.end));
        }
      }
      return slices.join("\n");
    },
  };
  return analyzer;
}

export function createGoProjectFromSource(source, options = {}) {
  const file = parseFile("<memory>", source, { handlerFile: true });
  file.packageName = options.packageName ?? file.packageName;
  return buildProject([file], { modulePath: options.modulePath ?? null });
}

export function createGoProjectFromSources(files, options = {}) {
  const parsed = files.map((entry) =>
    parseFile(entry.path, entry.source, { handlerFile: entry.handlerFile ?? false }),
  );
  return buildProject(parsed, { modulePath: options.modulePath ?? null });
}

export function loadGoProject(root, { fs, path }) {
  const filesToParse = [];
  const walk = (dir) => {
    if (!fs.existsSync(dir)) return;
    const entries = fs
      .readdirSync(dir, { withFileTypes: true })
      .sort((a, b) => a.name.localeCompare(b.name));
    for (const entry of entries) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) {
        if (entry.name === "node_modules" || entry.name === "testdata") continue;
        walk(full);
      } else if (entry.name.endsWith(".go") && !entry.name.endsWith("_test.go")) {
        const rel = path.relative(root, full).replace(/\\/g, "/");
        const handlerFile =
          rel.startsWith("internal/server/") || rel.startsWith("internal/agent/pi/");
        filesToParse.push({ path: rel, source: fs.readFileSync(full, "utf8"), handlerFile });
      }
    }
  };
  walk(path.join(root, "internal"));
  return createGoProjectFromSources(filesToParse, {
    modulePath: readModulePathWith(fs, path, root),
  });
}

function readModulePathWith(fs, path, root) {
  const goMod = path.join(root, "go.mod");
  if (!fs.existsSync(goMod)) return null;
  const match = fs.readFileSync(goMod, "utf8").match(/^\s*module\s+(\S+)/m);
  return match ? match[1] : null;
}

export function goHandledMessageTypesFromSource(goSource) {
  const tokens = tokenizeGo(goSource);
  const pairs = matchBrackets(tokens);
  const handled = new Set();
  for (let i = 0; i < tokens.length; i++) {
    if (tokens[i].kind !== "ident" || tokens[i].value !== "case") continue;
    let pos = i + 1;
    while (pos < tokens.length) {
      if (
        tokens[pos].kind === "punct" &&
        (tokens[pos].value === "(" || tokens[pos].value === "[" || tokens[pos].value === "{")
      ) {
        if (pairs.has(pos)) {
          pos = pairs.get(pos) + 1;
          continue;
        }
      }
      if (tokens[pos].value === ":") break;
      if (tokens[pos].kind === "string") handled.add(tokens[pos].value);
      if (tokens[pos].value === ";" || tokens[pos].line > tokens[pos - 1]?.endLine + 1) break;
      pos++;
    }
  }
  return handled;
}
