import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import {
  checkoutBranchSuggestionsQueryKey,
  checkoutDiffQueryKey,
  checkoutCommitsQueryKey,
  checkoutPrStatusQueryKey,
  checkoutStatusQueryKey,
  checkoutStashListQueryKey,
  invalidateCheckoutGitQueriesForConnection,
  invalidateCheckoutGitQueriesForServer,
} from "@/git/query-keys";
import {
  prPanePipelineQueryKey,
  prPaneTimelineQueryKey,
} from "@/git/pull-request-panel/query-keys";

describe("checkout query keys", () => {
  const serverId = "server-1";
  const cwd = "/tmp/repo";

  it("invalidates every query for a checkout without touching other checkouts", async () => {
    const queryClient = new QueryClient();
    const otherServerId = "server-2";

    queryClient.setQueryData(checkoutStatusQueryKey(serverId, cwd), { isGit: true });
    queryClient.setQueryData(checkoutDiffQueryKey(serverId, cwd, "base", "main", true), {
      files: [],
    });
    queryClient.setQueryData(checkoutPrStatusQueryKey(serverId, cwd), { status: { number: 12 } });
    queryClient.setQueryData(checkoutCommitsQueryKey(serverId, cwd), { commits: [] });
    queryClient.setQueryData(checkoutCommitsQueryKey(serverId, "/tmp/other"), { commits: [] });
    queryClient.setQueryData(checkoutBranchSuggestionsQueryKey(serverId, cwd), { branches: [] });
    queryClient.setQueryData(checkoutBranchSuggestionsQueryKey(serverId, "/tmp/other"), {
      branches: [],
    });
    queryClient.setQueryData(checkoutBranchSuggestionsQueryKey(otherServerId, cwd), {
      branches: [],
    });
    queryClient.setQueryData(checkoutStashListQueryKey(serverId, cwd), { entries: [] });
    queryClient.setQueryData(checkoutStashListQueryKey(serverId, "/tmp/other"), { entries: [] });
    queryClient.setQueryData(checkoutStashListQueryKey(otherServerId, cwd), { entries: [] });
    queryClient.setQueryData(prPaneTimelineQueryKey({ serverId, cwd, prNumber: 12 }), {
      items: [],
    });
    queryClient.setQueryData(prPaneTimelineQueryKey({ serverId, cwd, prNumber: 13 }), {
      items: [],
    });
    queryClient.setQueryData(
      prPanePipelineQueryKey({ serverId, cwd, pipelineId: 9001, changeRequestNumber: 1 }),
      {
        stages: [],
      },
    );
    queryClient.setQueryData(
      prPaneTimelineQueryKey({ serverId, cwd: "/tmp/other", prNumber: 12 }),
      { items: [] },
    );
    queryClient.setQueryData(
      prPanePipelineQueryKey({
        serverId,
        cwd: "/tmp/other",
        pipelineId: 9001,
        changeRequestNumber: 1,
      }),
      { stages: [] },
    );

    await invalidateCheckoutGitQueriesForConnection(queryClient, { serverId, cwd });

    expect(queryClient.getQueryState(checkoutStatusQueryKey(serverId, cwd))?.isInvalidated).toBe(
      true,
    );
    expect(
      queryClient.getQueryState(checkoutDiffQueryKey(serverId, cwd, "base", "main", true))
        ?.isInvalidated,
    ).toBe(true);
    expect(queryClient.getQueryState(checkoutPrStatusQueryKey(serverId, cwd))?.isInvalidated).toBe(
      true,
    );
    expect(queryClient.getQueryState(checkoutCommitsQueryKey(serverId, cwd))?.isInvalidated).toBe(
      true,
    );
    expect(
      queryClient.getQueryState(checkoutCommitsQueryKey(serverId, "/tmp/other"))?.isInvalidated,
    ).toBe(false);
    expect(
      queryClient.getQueryState(checkoutBranchSuggestionsQueryKey(serverId, cwd))?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(checkoutBranchSuggestionsQueryKey(serverId, "/tmp/other"))
        ?.isInvalidated,
    ).toBe(false);
    expect(
      queryClient.getQueryState(checkoutBranchSuggestionsQueryKey(otherServerId, cwd))
        ?.isInvalidated,
    ).toBe(false);
    expect(queryClient.getQueryState(checkoutStashListQueryKey(serverId, cwd))?.isInvalidated).toBe(
      true,
    );
    expect(
      queryClient.getQueryState(checkoutStashListQueryKey(serverId, "/tmp/other"))?.isInvalidated,
    ).toBe(false);
    expect(
      queryClient.getQueryState(checkoutStashListQueryKey(otherServerId, cwd))?.isInvalidated,
    ).toBe(false);
    expect(
      queryClient.getQueryState(prPaneTimelineQueryKey({ serverId, cwd, prNumber: 12 }))
        ?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(prPaneTimelineQueryKey({ serverId, cwd, prNumber: 13 }))
        ?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(
        prPanePipelineQueryKey({ serverId, cwd, pipelineId: 9001, changeRequestNumber: 1 }),
      )?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(
        prPaneTimelineQueryKey({ serverId, cwd: "/tmp/other", prNumber: 12 }),
      )?.isInvalidated,
    ).toBe(false);
    expect(
      queryClient.getQueryState(
        prPanePipelineQueryKey({
          serverId,
          cwd: "/tmp/other",
          pipelineId: 9001,
          changeRequestNumber: 1,
        }),
      )?.isInvalidated,
    ).toBe(false);

    queryClient.clear();
  });

  it("invalidates fetch-based checkout queries server-wide without touching other servers", async () => {
    const queryClient = new QueryClient();
    const otherServerId = "server-2";
    const otherCwd = "/tmp/repo-2";

    queryClient.setQueryData(checkoutStatusQueryKey(serverId, cwd), { isGit: true });
    queryClient.setQueryData(checkoutStatusQueryKey(serverId, otherCwd), { isGit: true });
    queryClient.setQueryData(checkoutPrStatusQueryKey(serverId, cwd), { status: { number: 12 } });
    queryClient.setQueryData(checkoutCommitsQueryKey(serverId, cwd), { commits: [] });
    queryClient.setQueryData(checkoutCommitsQueryKey(otherServerId, cwd), { commits: [] });
    queryClient.setQueryData(checkoutBranchSuggestionsQueryKey(serverId, cwd), { branches: [] });
    queryClient.setQueryData(checkoutBranchSuggestionsQueryKey(serverId, otherCwd), {
      branches: [],
    });
    queryClient.setQueryData(checkoutBranchSuggestionsQueryKey(otherServerId, cwd), {
      branches: [],
    });
    queryClient.setQueryData(checkoutStashListQueryKey(serverId, cwd), { entries: [] });
    queryClient.setQueryData(checkoutStashListQueryKey(serverId, otherCwd), { entries: [] });
    queryClient.setQueryData(checkoutStashListQueryKey(otherServerId, cwd), { entries: [] });
    queryClient.setQueryData(prPaneTimelineQueryKey({ serverId, cwd, prNumber: 12 }), {
      items: [],
    });
    queryClient.setQueryData(
      prPanePipelineQueryKey({ serverId, cwd, pipelineId: 9001, changeRequestNumber: 1 }),
      {
        stages: [],
      },
    );
    // Subscription-fed diff queries are deliberately not part of the server-wide sweep.
    queryClient.setQueryData(checkoutDiffQueryKey(serverId, cwd, "base", "main", true), {
      files: [],
    });
    queryClient.setQueryData(checkoutStatusQueryKey(otherServerId, cwd), { isGit: true });

    await invalidateCheckoutGitQueriesForServer(queryClient, serverId);

    expect(queryClient.getQueryState(checkoutStatusQueryKey(serverId, cwd))?.isInvalidated).toBe(
      true,
    );
    expect(
      queryClient.getQueryState(checkoutStatusQueryKey(serverId, otherCwd))?.isInvalidated,
    ).toBe(true);
    expect(queryClient.getQueryState(checkoutPrStatusQueryKey(serverId, cwd))?.isInvalidated).toBe(
      true,
    );
    expect(queryClient.getQueryState(checkoutCommitsQueryKey(serverId, cwd))?.isInvalidated).toBe(
      true,
    );
    expect(
      queryClient.getQueryState(checkoutCommitsQueryKey(otherServerId, cwd))?.isInvalidated,
    ).toBe(false);
    expect(
      queryClient.getQueryState(checkoutBranchSuggestionsQueryKey(serverId, cwd))?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(checkoutBranchSuggestionsQueryKey(serverId, otherCwd))
        ?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(checkoutBranchSuggestionsQueryKey(otherServerId, cwd))
        ?.isInvalidated,
    ).toBe(false);
    expect(queryClient.getQueryState(checkoutStashListQueryKey(serverId, cwd))?.isInvalidated).toBe(
      true,
    );
    expect(
      queryClient.getQueryState(checkoutStashListQueryKey(serverId, otherCwd))?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(checkoutStashListQueryKey(otherServerId, cwd))?.isInvalidated,
    ).toBe(false);
    expect(
      queryClient.getQueryState(prPaneTimelineQueryKey({ serverId, cwd, prNumber: 12 }))
        ?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(
        prPanePipelineQueryKey({ serverId, cwd, pipelineId: 9001, changeRequestNumber: 1 }),
      )?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(checkoutDiffQueryKey(serverId, cwd, "base", "main", true))
        ?.isInvalidated,
    ).toBe(false);
    expect(
      queryClient.getQueryState(checkoutStatusQueryKey(otherServerId, cwd))?.isInvalidated,
    ).toBe(false);

    queryClient.clear();
  });

  it("keys branch suggestions and stash lists by server and directory", () => {
    expect(checkoutBranchSuggestionsQueryKey(serverId, cwd)).toEqual([
      "branchSuggestions",
      serverId,
      cwd,
    ]);
    expect(checkoutStashListQueryKey(serverId, cwd)).toEqual(["stashList", serverId, cwd]);
    expect(checkoutBranchSuggestionsQueryKey(serverId, "/tmp/other")).not.toEqual(
      checkoutBranchSuggestionsQueryKey(serverId, cwd),
    );
    expect(checkoutStashListQueryKey("server-2", cwd)).not.toEqual(
      checkoutStashListQueryKey(serverId, cwd),
    );
  });
});
