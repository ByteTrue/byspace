// Extracts the production structural contract from the canonical Zod declaration graph.
// The TypeScript schemas remain the single authoring source; no second handwritten contract is stored.

function schemaTypeName(schemaName) {
  let name = schemaName.endsWith("Schema") ? schemaName.slice(0, -"Schema".length) : schemaName;
  if (name.endsWith("Message")) name = name.slice(0, -"Message".length);
  return name;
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

export function extractProtocolContract(program, { message, schemaName }) {
  let rootBinding = null;
  for (const mod of program.modules.values()) {
    if (mod.declarations.has(schemaName)) {
      if (rootBinding) throw new Error(`schema ${schemaName} is declared more than once`);
      rootBinding = { mod, name: schemaName };
    }
  }
  if (!rootBinding) throw new Error(`schema ${schemaName} was not found in protocol modules`);

  const types = {};
  const building = new Set();

  function bindingForRef(ref) {
    if (!ref?.mod?.declarations?.has(ref.name)) {
      throw new Error(`reference ${ref?.name ?? "<unknown>"} has no declaration`);
    }
    return { mod: ref.mod, name: ref.name };
  }

  function contractNameForBinding(binding) {
    return schemaTypeName(binding.name);
  }

  function registerNamed(binding, node, where) {
    const typeName = contractNameForBinding(binding);
    if (types[typeName]) return typeName;
    if (building.has(typeName)) {
      throw new Error(`${where}: recursive schema type ${typeName} is not supported yet`);
    }
    building.add(typeName);
    types[typeName] = {};
    try {
      types[typeName] = convertNamedType(typeName, node, where);
    } finally {
      building.delete(typeName);
    }
    return typeName;
  }

  function convertNamedType(typeName, node, where) {
    assertSupported(node, where);
    if (node.kind === "object") {
      if (node.unknownKeys === "strict") {
        throw new Error(
          `${where}: strict object schemas are not supported by the protocol generator`,
        );
      }
      const contractType = { kind: "object" };
      if (node.unknownKeys === "passthrough") contractType.unknownKeys = "passthrough";
      contractType.fields = node.fields.map((field) =>
        convertField(field, typeName, `${where}.${field.name}`),
      );
      return contractType;
    }
    if (node.kind === "union") {
      return convertDiscriminatedUnion(node, where);
    }
    if (node.kind === "enum") return convertEnum(node, where);
    throw new Error(`${where}: unsupported named type kind ${node.kind}`);
  }

  function convertDiscriminatedUnion(node, where) {
    if (!node.discriminator) {
      throw new Error(`${where}: plain union schemas are not supported by the protocol generator`);
    }
    const variants = [];
    const seenRefs = new Set();
    const refs = node.variantRefs ?? [];
    for (const ref of refs) {
      if (!ref) {
        throw new Error(`${where}: every discriminated-union variant must be a named schema`);
      }
      const binding = bindingForRef(ref);
      const key = `${binding.mod.file}#${binding.name}`;
      if (seenRefs.has(key)) continue;
      seenRefs.add(key);
      const resolved = program.resolveNode({ kind: "ref", mod: binding.mod, name: binding.name });
      assertSupported(resolved, `${where} variant ${binding.name}`);
      const name = registerNamed(binding, resolved, `${where} variant ${binding.name}`);
      variants.push({ kind: "ref", name });
    }
    if (variants.length === 0) {
      throw new Error(`${where}: discriminated union has no variants`);
    }
    return { kind: "discriminatedUnion", discriminator: node.discriminator, variants };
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
    if (resolved.unsupported?.length) {
      throw new Error(
        `${where}: unsupported schema modifier(s): ${resolved.unsupported.join(", ")}`,
      );
    }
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
    if (flags.defaultValue !== undefined) contractField.default = flags.defaultValue;
    return contractField;
  }

  function convertType(raw, resolved, context) {
    const { where } = context;
    assertSupported(raw, where);
    assertSupported(resolved, where);
    if (resolved.unsupported?.length) {
      throw new Error(
        `${where}: unsupported schema modifier(s): ${resolved.unsupported.join(", ")}`,
      );
    }
    if (raw.kind === "ref") {
      if (resolved.kind === "object" || resolved.kind === "union" || resolved.kind === "enum") {
        const binding = bindingForRef(raw);
        const name = registerNamed(binding, resolved, where);
        return { kind: "ref", name };
      }
    }
    if (resolved.kind === "object") {
      const typeName = context.syntheticName;
      if (!typeName) throw new Error(`${where}: inline object has no type name`);
      if (!types[typeName]) {
        building.add(typeName);
        try {
          types[typeName] = convertNamedType(typeName, resolved, where);
        } finally {
          building.delete(typeName);
        }
      }
      return { kind: "ref", name: typeName };
    }
    if (resolved.kind === "union") {
      if (!resolved.discriminator) {
        throw new Error(
          `${where}: plain union schemas are not supported by the protocol generator`,
        );
      }
      const typeName = context.syntheticName;
      if (!typeName) throw new Error(`${where}: inline union has no type name`);
      if (!types[typeName]) {
        building.add(typeName);
        try {
          types[typeName] = convertDiscriminatedUnion(resolved, where);
        } finally {
          building.delete(typeName);
        }
      }
      return { kind: "ref", name: typeName };
    }
    return convertInline(resolved, context);
  }

  function convertStringInline(node, where) {
    const type = { kind: "string" };
    if (node.minLength !== undefined) {
      if (!Number.isInteger(node.minLength) || node.minLength < 0) {
        throw new Error(`${where}: string minLength must be a non-negative integer`);
      }
      type.minLength = node.minLength;
    }
    if (node.maxLength !== undefined) {
      throw new Error(`${where}: string maxLength is not supported by the protocol generator yet`);
    }
    if (node.pattern !== undefined) {
      if (node.pattern !== "\\S") {
        throw new Error(`${where}: only the \\S string pattern is supported`);
      }
      type.pattern = "\\S";
    }
    return type;
  }

  function convertNumberInline(node, where) {
    const type = { kind: "number" };
    if (node.integer) type.integer = true;
    if (node.exclusiveMinimum !== undefined || node.exclusiveMaximum !== undefined) {
      throw new Error(`${where}: exclusive numeric bounds are not supported`);
    }
    if (node.maximum !== undefined) {
      throw new Error(`${where}: numeric maximum is not supported by the protocol generator yet`);
    }
    if (node.minimum !== undefined) {
      if (typeof node.minimum !== "number") throw new Error(`${where}: invalid numeric minimum`);
      type.minimum = node.minimum;
    }
    return type;
  }

  function convertArrayInline(node, context) {
    const itemResolved = program.resolveNode(node.item);
    const itemFlags = fieldFlags(node.item, itemResolved);
    if (itemFlags.optional || itemFlags.nullable || itemFlags.defaultValue !== undefined) {
      throw new Error(
        `${context.where}: array items cannot carry optionality, nullability or defaults`,
      );
    }
    return {
      kind: "array",
      items: convertType(node.item, itemResolved, {
        ...context,
        syntheticName: `${context.syntheticName ?? context.parentTypeName}Item`,
        where: `${context.where}[]`,
      }),
    };
  }

  function convertInline(node, context) {
    const { where } = context;
    assertSupported(node, where);
    switch (node.kind) {
      case "string":
        return convertStringInline(node, where);
      case "number":
        return convertNumberInline(node, where);
      case "boolean":
        return { kind: "boolean" };
      case "unknown":
        return { kind: "unknown" };
      case "literal":
        if (typeof node.value !== "string") {
          throw new Error(`${where}: only string literals are supported in wire contracts`);
        }
        return { kind: "literal", value: node.value };
      case "enum":
        return convertEnum(node, where);
      case "array":
        return convertArrayInline(node, context);
      case "record": {
        const valueResolved = program.resolveNode(node.values);
        return {
          kind: "record",
          values: convertType(node.values, valueResolved, {
            ...context,
            syntheticName: `${context.syntheticName ?? context.parentTypeName}Value`,
            where: `${where} (record value)`,
          }),
        };
      }
      default:
        throw new Error(`${where}: unsupported schema kind ${node.kind}`);
    }
  }

  const rootNode = program.evalDeclaration(rootBinding.mod, rootBinding.name);
  const resolvedRoot = program.resolveNode(rootNode);
  assertSupported(rootNode, schemaName);
  assertSupported(resolvedRoot, schemaName);
  if (resolvedRoot.kind !== "object" && resolvedRoot.kind !== "union") {
    throw new Error(`message ${message}: root schema must be an object or discriminated union`);
  }
  const rootTypeName = registerNamed(rootBinding, resolvedRoot, schemaName);
  return {
    contractVersion: 1,
    messages: { [message]: { $ref: rootTypeName } },
    types,
  };
}

export function extractDomainContract(program, domain) {
  return extractProtocolContract(program, {
    message: domain.message,
    schemaName: domain.schemaName,
  });
}
