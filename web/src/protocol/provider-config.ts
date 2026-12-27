import { z } from "zod";

const ProviderOverrideThinkingOptionSchema = z.object({
  id: z.string(),
  label: z.string(),
  description: z.string().optional(),
  isDefault: z.boolean().optional(),
});

export const ProviderOverrideModelSchema = z.object({
  id: z.string().min(1),
  label: z.string().min(1),
  description: z.string().optional(),
  isDefault: z.boolean().optional(),
  thinkingOptions: z.array(ProviderOverrideThinkingOptionSchema).optional(),
});

export const ProviderOverrideSchema = z.object({
  extends: z.string().optional(),
  label: z.string().optional(),
  description: z.string().optional(),
  command: z.array(z.string().min(1)).min(1).optional(),
  env: z.record(z.string(), z.string()).optional(),
  unsetEnv: z.array(z.string()).optional(),
  options: z.record(z.string(), z.unknown()).optional(),
  params: z.record(z.string(), z.unknown()).optional(),
  models: z.array(ProviderOverrideModelSchema).optional(),
  additionalModels: z.array(ProviderOverrideModelSchema).optional(),
  shownModels: z.array(z.string().min(1)).optional(),
  disallowedTools: z.array(z.string()).optional(),
  enabled: z.boolean().optional(),
});

const BUILTIN_PROVIDER_IDS = ["claude", "codex", "opencode", "pi"] as const;
const OPT_IN_NATIVE_PROVIDER_IDS = ["omp", "muse", "agy", "antigravity"] as const;
const KNOWN_PROVIDER_IDS = new Set<string>([
  ...BUILTIN_PROVIDER_IDS,
  ...OPT_IN_NATIVE_PROVIDER_IDS,
]);
const KNOWN_EXTENDS_VALUES = new Set<string>([...KNOWN_PROVIDER_IDS, "acp"]);
const PROVIDER_ID_PATTERN = /^[a-z][a-z0-9-]*$/;

type ProviderOverrideValue = z.infer<typeof ProviderOverrideSchema>;
interface ProviderOverrideIssue {
  field: string;
  message: string;
}

const BUILTIN_PROVIDER_ID_SET = new Set<string>(BUILTIN_PROVIDER_IDS);

function providerChainHasCommand(
  providers: Record<string, ProviderOverrideValue>,
  startId: string,
): boolean {
  const seen = new Set<string>();
  let id: string | undefined = startId;
  while (id && !seen.has(id)) {
    seen.add(id);
    const entry: ProviderOverrideValue | undefined = providers[id];
    if (!entry) return false;
    const command = entry.command;
    if (command && command.length > 0 && command[0].trim().length > 0) return true;
    if (!entry.extends || entry.extends === id || entry.extends === "acp") return false;
    id = entry.extends;
  }
  return false;
}

function resolveExtendsIssue(
  providers: Record<string, ProviderOverrideValue>,
  providerId: string,
  provider: ProviderOverrideValue,
  extendsId: string,
): ProviderOverrideIssue | null {
  if (extendsId === providerId) {
    return KNOWN_PROVIDER_IDS.has(providerId)
      ? null
      : {
          field: "extends",
          message: `Provider "${providerId}" extends unknown provider "${extendsId}".`,
        };
  }
  if (
    !KNOWN_EXTENDS_VALUES.has(extendsId) &&
    !Object.prototype.hasOwnProperty.call(providers, extendsId)
  ) {
    return {
      field: "extends",
      message: `Provider "${providerId}" extends unknown provider "${extendsId}".`,
    };
  }
  if (extendsId === "acp" && !provider.command) {
    return {
      field: "command",
      message: `Provider "${providerId}" extending "acp" must declare command.`,
    };
  }

  const seen = new Set<string>([providerId]);
  let nextId: string | undefined = extendsId;
  while (nextId) {
    if (nextId === "acp") return null;
    if (seen.has(nextId)) {
      return {
        field: "extends",
        message: `Provider "${providerId}" has a cyclic extends chain.`,
      };
    }
    seen.add(nextId);
    if (!Object.prototype.hasOwnProperty.call(providers, nextId)) return null;
    const base: ProviderOverrideValue = providers[nextId];
    if (base.enabled === false && !BUILTIN_PROVIDER_ID_SET.has(nextId)) {
      return {
        field: "extends",
        message: `Provider "${providerId}" extends disabled provider "${nextId}".`,
      };
    }
    if (base.extends === "acp" && !providerChainHasCommand(providers, nextId)) {
      return {
        field: "extends",
        message: `Provider "${providerId}" extends commandless ACP provider "${nextId}".`,
      };
    }
    const baseExtends = base.extends;
    if (!baseExtends || baseExtends === nextId) return null;
    if (
      !KNOWN_EXTENDS_VALUES.has(baseExtends) &&
      !Object.prototype.hasOwnProperty.call(providers, baseExtends)
    ) {
      return {
        field: "extends",
        message: `Provider "${providerId}" extends unknown provider "${baseExtends}".`,
      };
    }
    nextId = baseExtends;
  }
  return null;
}

export const ProviderOverridesSchema = z
  .record(z.string(), ProviderOverrideSchema)
  .superRefine((providers: Record<string, ProviderOverrideValue>, ctx) => {
    for (const [providerId, provider] of Object.entries(providers)) {
      if (!PROVIDER_ID_PATTERN.test(providerId)) {
        ctx.addIssue({
          code: z.ZodIssueCode.custom,
          path: [providerId],
          message: `Provider ID "${providerId}" must match ${PROVIDER_ID_PATTERN}.`,
        });
      }

      const isBuiltinProvider = BUILTIN_PROVIDER_ID_SET.has(providerId);
      if (!isBuiltinProvider && !provider.extends) {
        ctx.addIssue({
          code: z.ZodIssueCode.custom,
          path: [providerId, "extends"],
          message: `Custom provider "${providerId}" must declare extends.`,
        });
      }

      if (!isBuiltinProvider && !provider.label) {
        ctx.addIssue({
          code: z.ZodIssueCode.custom,
          path: [providerId, "label"],
          message: `Custom provider "${providerId}" must declare label.`,
        });
      }

      if (!provider.extends) continue;
      const issue = resolveExtendsIssue(providers, providerId, provider, provider.extends);
      if (issue) {
        ctx.addIssue({
          code: z.ZodIssueCode.custom,
          path: [providerId, issue.field],
          message: issue.message,
        });
      }
    }
  });

export type ProviderOverrideModel = z.infer<typeof ProviderOverrideModelSchema>;
export type ProviderOverride = z.infer<typeof ProviderOverrideSchema>;
export type ProviderOverrides = z.infer<typeof ProviderOverridesSchema>;
