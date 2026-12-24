import { z } from "zod";

const DirectoryCheckoutSchema = z.object({
  cwd: z.string(),
  isGit: z.literal(false),
  currentBranch: z.null(),
  remoteUrl: z.null(),
  worktreeRoot: z.null(),
  isBySpaceOwnedWorktree: z.literal(false),
  mainRepoRoot: z.null(),
});

const gitCheckoutFields = {
  cwd: z.string(),
  isGit: z.literal(true),
  currentBranch: z.string().nullable(),
  remoteUrl: z.string().nullable(),
  worktreeRoot: z.string(),
};

// Neither boolean distinguishes all three variants. A nested discriminated
// union also makes zod-aot compare isGit to the string "false" and omit Git.
const CheckoutSchema = z.union([
  DirectoryCheckoutSchema,
  z.object({
    ...gitCheckoutFields,
    isBySpaceOwnedWorktree: z.literal(false),
    mainRepoRoot: z.string().nullable(),
  }),
  z.object({
    ...gitCheckoutFields,
    isBySpaceOwnedWorktree: z.literal(true),
    mainRepoRoot: z.string(),
  }),
]);

export const ProjectPlacementPayloadSchema = z.object({
  projectKey: z.string(),
  projectName: z.string(),
  workspaceName: z.string().nullable().optional(),
  checkout: CheckoutSchema,
});

export type ProjectPlacementPayload = z.infer<typeof ProjectPlacementPayloadSchema>;
