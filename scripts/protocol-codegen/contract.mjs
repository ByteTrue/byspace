// Extracts the production structural contract from the canonical Zod declaration graph.
// The TypeScript schemas remain the single authoring source; no second handwritten contract is stored.

function schemaTypeName(schemaName) {
  return schemaName.endsWith("Schema") ? schemaName.slice(0, -"Schema".length) : schemaName;
}

function pascalCase(value) {
  return value
    .split(/[^A-Za-z0-9]+/)
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join("");
}

function fieldFlags(raw, resolved) {
  const hasDefault = Boolean(raw.hasDefault || resolved.hasDefault);
  const defaultValue = raw.hasDefault ? raw.defaultValue : resolved.defaultValue;
  return {
    optional: Boolean(raw.optional || resolved.optional),
    nullable: Boolean(raw.nullable || resolved.nullable),
    ...(hasDefault ? { defaultValue } : {}),
    ...(hasDefault && defaultValue === undefined ? { unsupportedDefault: true } : {}),
  };
}

function assertSupported(node, where) {
  if (!node) throw new Error(`${where}: schema statement did not resolve`);
  if (node.unsupported?.length) {
    throw new Error(`${where}: unsupported schema modifier(s): ${node.unsupported.join(", ")}`);
  }
}

function isScalarLiteral(value) {
  return (
    value === null ||
    typeof value === "string" ||
    typeof value === "number" ||
    typeof value === "boolean"
  );
}

function findSchemaBinding(program, schemaName) {
  let rootBinding = null;
  for (const mod of program.modules.values()) {
    if (mod.declarations.has(schemaName)) {
      if (rootBinding) throw new Error(`schema ${schemaName} is declared more than once`);
      rootBinding = { mod, name: schemaName };
    }
  }
  if (!rootBinding) throw new Error(`schema ${schemaName} was not found in protocol modules`);
  return rootBinding;
}

export function extractProtocolContracts(program, { messages }) {
  if (!Array.isArray(messages) || messages.length === 0) {
    throw new Error("protocol contract needs at least one message");
  }
  const types = {};
  const typeIdentities = new Map();
  const building = new Set();
  const messageRefs = {};

  function bindingForRef(ref) {
    if (!ref?.mod?.declarations?.has(ref.name)) {
      throw new Error(`reference ${ref?.name ?? "<unknown>"} has no declaration`);
    }
    return { mod: ref.mod, name: ref.name };
  }

  function contractNameForBinding(binding) {
    return schemaTypeName(binding.name);
  }

  function bindingIdentity(binding) {
    return `binding:${binding.mod.file}#${binding.name}`;
  }

  function allocateSyntheticName(baseName, identity, where) {
    if (!baseName) throw new Error(`${where}: inline schema has no type name`);
    let candidate = baseName;
    let suffix = 2;
    while (typeIdentities.has(candidate) && typeIdentities.get(candidate) !== identity) {
      candidate = `${baseName}${suffix}`;
      suffix += 1;
    }
    typeIdentities.set(candidate, identity);
    return candidate;
  }

  function registerNamed(binding, node, where) {
    const typeName = contractNameForBinding(binding);
    const identity = bindingIdentity(binding);
    if (types[typeName]) {
      if (typeIdentities.get(typeName) !== identity) {
        throw new Error(
          `${where}: schema type name collision ${typeName} between ${typeIdentities.get(typeName)} and ${identity}`,
        );
      }
      return typeName;
    }
    if (building.has(typeName)) return typeName;
    if (typeIdentities.has(typeName) && typeIdentities.get(typeName) !== identity) {
      throw new Error(
        `${where}: schema type name collision ${typeName} between ${typeIdentities.get(typeName)} and ${identity}`,
      );
    }
    typeIdentities.set(typeName, identity);
    const previousType = types[typeName];
    building.add(typeName);
    types[typeName] = { kind: "pending" };
    try {
      types[typeName] = convertNamedType(typeName, node, where);
    } catch (error) {
      if (previousType === undefined) delete types[typeName];
      else types[typeName] = previousType;
      throw error;
    } finally {
      building.delete(typeName);
    }
    return typeName;
  }

  function registerSynthetic(baseName, identity, node, where) {
    const typeName = allocateSyntheticName(baseName, identity, where);
    if (types[typeName]) return typeName;
    if (building.has(typeName)) return typeName;
    building.add(typeName);
    types[typeName] = { kind: "pending" };
    try {
      types[typeName] = convertNamedType(typeName, node, where);
    } catch (error) {
      delete types[typeName];
      throw error;
    } finally {
      building.delete(typeName);
    }
    return typeName;
  }

  function convertNamedType(typeName, node, where) {
    assertSupported(node, where);
    if (node.kind === "object") return convertObject(typeName, node, where);
    if (node.kind === "union") {
      if (node.discriminator !== undefined) return convertDiscriminatedUnion(node, typeName, where);
      return convertPlainUnion(node, typeName, where);
    }
    if (node.kind === "enum") return convertEnum(node, where);
    if (node.kind === "literal") {
      if (!isScalarLiteral(node.value)) {
        throw new Error(`${where}: only scalar literals are supported in wire contracts`);
      }
      return { kind: "literal", value: node.value };
    }
    throw new Error(`${where}: unsupported named type kind ${node.kind}`);
  }

  function convertObject(typeName, node, where) {
    const contractType = { kind: "object" };
    if (node.unknownKeys === "passthrough") contractType.unknownKeys = "passthrough";
    else if (node.unknownKeys === "strict") contractType.unknownKeys = "strict";
    else if (node.unknownKeys === "catchall") {
      contractType.unknownKeys = "catchall";
      const catchallNode = program.resolveNode(node.catchall);
      assertSupported(catchallNode, `${where} (catchall)`);
      contractType.catchall = convertType(node.catchall, catchallNode, {
        parentTypeName: typeName,
        syntheticName: `${typeName}Catchall`,
        where: `${where} (catchall)`,
      });
    }
    const seen = new Set();
    contractType.fields = node.fields.map((field) => {
      if (seen.has(field.name)) throw new Error(`${where}: duplicate field ${field.name}`);
      seen.add(field.name);
      return convertField(field, typeName, `${where}.${field.name}`);
    });
    return contractType;
  }

  function tagOfVariant(node, discriminator, where) {
    if (node.kind !== "object") {
      throw new Error(
        `${where}: every ${String(discriminator)} discriminator variant must be an object`,
      );
    }
    const tagField = node.fields.find((field) => field.name === discriminator);
    if (!tagField) {
      throw new Error(`${where}: variant is missing discriminator field ${String(discriminator)}`);
    }
    const resolved = program.resolveNode(tagField.schema);
    if (resolved.kind !== "literal" || !isScalarLiteral(resolved.value)) {
      throw new Error(
        `${where}: variant discriminator ${String(discriminator)} must be a scalar literal`,
      );
    }
    return resolved.value;
  }

  function convertDiscriminatedUnion(node, typeName, where) {
    if (!isScalarLiteral(node.discriminator)) {
      throw new Error(`${where}: discriminated union discriminator must be a scalar literal`);
    }
    const variants = [];
    const seenRefs = new Set();
    const extraFields = node.extraFields ?? [];
    const rawVariants = node.variants ?? [];
    if (rawVariants.length === 0) {
      throw new Error(`${where}: discriminated union has no variants`);
    }
    for (let index = 0; index < rawVariants.length; index++) {
      const rawVariant = rawVariants[index];
      const ref = node.variantRefs?.[index] ?? null;
      let variantNode;
      let variantName;
      if (ref) {
        const binding = bindingForRef(ref);
        const key = bindingIdentity(binding);
        if (seenRefs.has(key)) continue;
        seenRefs.add(key);
        variantNode = program.resolveNode({ kind: "ref", mod: binding.mod, name: binding.name });
        assertSupported(variantNode, `${where} variant ${binding.name}`);
        if (extraFields.length > 0) {
          const identity = `merged:${key}:${where}`;
          const tag = tagOfVariant(
            variantNode.kind === "object" ? variantNode : { kind: "object", fields: [] },
            node.discriminator,
            where,
          );
          const wrapped = mergeObjectFields(variantNode, extraFields, where);
          const base = `${typeName}${pascalCase(String(tag)) || "Variant"}`;
          variantName = registerSynthetic(base, identity, wrapped, where);
        } else {
          variantName = registerNamed(binding, variantNode, `${where} variant ${binding.name}`);
        }
      } else {
        if (!rawVariant)
          throw new Error(`${where}: discriminated-union variant ${index} did not resolve`);
        variantNode = program.resolveNode(rawVariant);
        assertSupported(variantNode, `${where} variant ${index}`);
        const tag = tagOfVariant(variantNode, node.discriminator, where);
        const merged =
          extraFields.length > 0 ? mergeObjectFields(variantNode, extraFields, where) : variantNode;
        const base = `${typeName}${pascalCase(String(tag)) || "Variant"}`;
        const identity = `inline:${where}:${index}:${String(tag)}`;
        variantName = registerSynthetic(base, identity, merged, where);
      }
      variants.push({ kind: "ref", name: variantName });
    }
    if (variants.length === 0) {
      throw new Error(`${where}: discriminated union has no variants`);
    }
    return { kind: "discriminatedUnion", discriminator: node.discriminator, variants };
  }

  function mergeObjectFields(variantNode, extraFields, where) {
    if (variantNode.kind !== "object") {
      throw new Error(`${where}: only object union variants can be merged with extra fields`);
    }
    const names = new Set(variantNode.fields.map((field) => field.name));
    const merged = [...variantNode.fields];
    for (const field of extraFields) {
      if (names.has(field.name)) {
        merged[merged.findIndex((entry) => entry.name === field.name)] = field;
      } else {
        names.add(field.name);
        merged.push(field);
      }
    }
    return {
      ...variantNode,
      kind: "object",
      fields: merged,
    };
  }

  function convertPlainUnion(node, typeName, where) {
    const rawVariants = node.variants ?? [];
    if (rawVariants.length === 0) throw new Error(`${where}: union has no variants`);
    const variants = rawVariants.map((rawVariant, index) => {
      if (!rawVariant) throw new Error(`${where}: union variant ${index} did not resolve`);
      const resolved = program.resolveNode(rawVariant);
      assertSupported(resolved, `${where} variant ${index}`);
      return convertResolvedVariant(resolved, {
        parentTypeName: typeName,
        syntheticName: `${typeName}Variant${index + 1}`,
        where: `${where} variant ${index}`,
      });
    });
    const extraFields = (node.extraFields ?? []).map((field) =>
      convertField(field, typeName, `${where}.${field.name}`),
    );
    return extraFields.length > 0
      ? { kind: "union", variants, extraFields }
      : { kind: "union", variants };
  }

  function convertResolvedVariant(node, context) {
    const { where } = context;
    assertSupported(node, where);
    if (node.kind === "object") {
      const identity = `inline:${where}`;
      const name = registerSynthetic(context.syntheticName, identity, node, where);
      return { kind: "ref", name };
    }
    if (node.kind === "union") {
      if (node.discriminator !== undefined) {
        const identity = `inline-union:${where}`;
        const name = registerSynthetic(context.syntheticName, identity, node, where);
        return { kind: "ref", name };
      }
      return convertPlainUnion(node, context.syntheticName, where);
    }
    return convertInline(node, context);
  }

  function convertEnum(node, where) {
    if (!Array.isArray(node.values) || node.values.length === 0) {
      throw new Error(`${where}: enum schema has no string values`);
    }
    if (!node.values.every((value) => typeof value === "string")) {
      throw new Error(`${where}: only string enums are supported`);
    }
    return { kind: "enum", values: [...node.values] };
  }

  function convertField(field, parentTypeName, where) {
    const raw = field.schema;
    const resolved = program.resolveNode(raw);
    assertSupported(raw, where);
    assertSupported(resolved, where);
    const flags = fieldFlags(raw, resolved);
    if (flags.unsupportedDefault) {
      throw new Error(`${where}: default value could not be resolved`);
    }
    const contractField = {
      name: field.name,
      type: convertType(raw, resolved, {
        parentTypeName,
        syntheticName: `${parentTypeName}${pascalCase(field.name)}`,
        where,
      }),
    };
    if (flags.optional) contractField.optional = true;
    if (flags.nullable) contractField.nullable = true;
    if (Object.prototype.hasOwnProperty.call(flags, "defaultValue")) {
      contractField.default = flags.defaultValue;
    }
    return contractField;
  }

  function convertType(raw, resolved, context) {
    const { where } = context;
    assertSupported(raw, where);
    assertSupported(resolved, where);
    if (raw.kind === "ref") {
      if (resolved.kind === "object" || resolved.kind === "union" || resolved.kind === "enum") {
        const binding = bindingForRef(raw);
        const name = registerNamed(binding, resolved, where);
        return { kind: "ref", name };
      }
    }
    if (resolved.kind === "object") {
      const typeName = context.syntheticName;
      const identity = `inline:${where}`;
      const name = registerSynthetic(typeName, identity, resolved, where);
      return { kind: "ref", name };
    }
    if (resolved.kind === "union") {
      const typeName = context.syntheticName;
      if (resolved.discriminator !== undefined) {
        const identity = `inline-union:${where}`;
        const name = registerSynthetic(typeName, identity, resolved, where);
        return { kind: "ref", name };
      }
      return convertPlainUnion(resolved, typeName, where);
    }
    return convertInline(resolved, context);
  }

  function convertStringInline(node, where) {
    const type = { kind: "string" };
    if (node.trimmed === true) type.trimmed = true;
    if (node.minLength !== undefined) {
      if (!Number.isInteger(node.minLength) || node.minLength < 0) {
        throw new Error(`${where}: string minLength must be a non-negative integer`);
      }
      type.minLength = node.minLength;
    }
    if (node.maxLength !== undefined) {
      if (!Number.isInteger(node.maxLength) || node.maxLength < 0) {
        throw new Error(`${where}: string maxLength must be a non-negative integer`);
      }
      type.maxLength = node.maxLength;
    }
    if (node.pattern !== undefined) {
      if (typeof node.pattern !== "string") {
        throw new Error(`${where}: string pattern could not be resolved`);
      }
      type.pattern = node.pattern;
      if (node.patternFlags) type.patternFlags = node.patternFlags;
    }
    return type;
  }

  function convertNumberInline(node, where) {
    const type = { kind: "number" };
    if (node.integer) type.integer = true;
    for (const key of ["minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"]) {
      if (node[key] === undefined) continue;
      if (typeof node[key] !== "number" || !Number.isFinite(node[key])) {
        throw new Error(`${where}: invalid numeric ${key}`);
      }
      type[key] = node[key];
    }
    return type;
  }

  function convertArrayInline(node, context) {
    const { where } = context;
    const itemResolved = program.resolveNode(node.item);
    const itemFlags = fieldFlags(node.item, itemResolved);
    if (itemFlags.optional || itemFlags.nullable || itemFlags.defaultValue !== undefined) {
      throw new Error(`${where}: array items cannot carry optionality, nullability or defaults`);
    }
    const type = {
      kind: "array",
      items: convertType(node.item, itemResolved, {
        ...context,
        syntheticName: `${context.syntheticName ?? context.parentTypeName}Item`,
        where: `${where}[]`,
      }),
    };
    for (const [sourceKey, targetKey] of [
      ["minItems", "minItems"],
      ["maxItems", "maxItems"],
    ]) {
      if (node[sourceKey] === undefined) continue;
      if (!Number.isInteger(node[sourceKey]) || node[sourceKey] < 0) {
        throw new Error(`${where}: array ${sourceKey} must be a non-negative integer`);
      }
      type[targetKey] = node[sourceKey];
    }
    return type;
  }

  function convertRecord(node, context) {
    const { where } = context;
    const keyNode = node.key ?? { kind: "string" };
    const keyResolved = program.resolveNode(keyNode);
    assertSupported(keyResolved, where);
    const keyType = convertType(keyNode, keyResolved, {
      ...context,
      syntheticName: `${context.syntheticName ?? context.parentTypeName}Key`,
      where: `${where} (record key)`,
    });
    if (keyType.kind !== "string") {
      throw new Error(`${where}: record keys must be strings`);
    }
    const valuesResolved = program.resolveNode(node.values);
    assertSupported(valuesResolved, where);
    const values = convertType(node.values, valuesResolved, {
      ...context,
      syntheticName: `${context.syntheticName ?? context.parentTypeName}Value`,
      where: `${where} (record value)`,
    });
    return { kind: "record", keys: keyType, values };
  }

  function convertInline(node, context) {
    const { where } = context;
    assertSupported(node, where);
    switch (node.kind) {
      case "string":
        return convertStringInline(node, where);
      case "guid":
        return { kind: "string", format: "guid" };
      case "number":
        return convertNumberInline(node, where);
      case "boolean":
        return { kind: "boolean" };
      case "unknown":
      case "any":
        return { kind: "unknown" };
      case "json":
        return { kind: "json" };
      case "null":
        return { kind: "literal", value: null };
      case "literal":
        if (!isScalarLiteral(node.value)) {
          throw new Error(`${where}: only scalar literals are supported in wire contracts`);
        }
        return { kind: "literal", value: node.value };
      case "enum":
        return convertEnum(node, where);
      case "array":
        return convertArrayInline(node, context);
      case "record":
        return convertRecord(node, context);
      default:
        throw new Error(`${where}: unsupported schema kind ${node.kind}`);
    }
  }

  for (const entry of messages) {
    const rootBinding = findSchemaBinding(program, entry.schemaName);
    const rootNode = program.evalDeclaration(rootBinding.mod, rootBinding.name);
    const resolvedRoot = program.resolveNode(rootNode);
    assertSupported(rootNode, entry.schemaName);
    assertSupported(resolvedRoot, entry.schemaName);
    if (resolvedRoot.kind !== "object" && resolvedRoot.kind !== "union") {
      throw new Error(`${entry.message}: root schema must be an object or discriminated union`);
    }
    const rootTypeName = registerNamed(rootBinding, resolvedRoot, entry.schemaName);
    if (messageRefs[entry.message] && messageRefs[entry.message].$ref !== rootTypeName) {
      throw new Error(`message ${entry.message} maps to more than one schema type`);
    }
    messageRefs[entry.message] = { $ref: rootTypeName };
  }

  return {
    contractVersion: 1,
    messages: messageRefs,
    types,
  };
}

export function extractProtocolContract(program, { message, schemaName }) {
  return extractProtocolContracts(program, { messages: [{ message, schemaName }] });
}

export function extractDomainContract(program, domain) {
  const messages = domain.messages?.length
    ? domain.messages
    : [{ message: domain.message, schemaName: domain.schemaName }];
  return extractProtocolContracts(program, { messages });
}
