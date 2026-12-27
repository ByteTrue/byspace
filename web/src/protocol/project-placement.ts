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

const GitCheckoutSchema = z.discriminatedUnion("isBySpaceOwnedWorktree", [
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
  checkout: z.discriminatedUnion("isGit", [DirectoryCheckoutSchema, GitCheckoutSchema]),
});

export type { ProjectPlacementPayload } from "./generated/domains/agent-messages.gen.js";
