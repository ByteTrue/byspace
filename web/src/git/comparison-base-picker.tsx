import { useCallback, useMemo, useEffect, useRef, useState } from "react";
import { useFetchQuery } from "@/data/query";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import { checkoutStatusQueryKey } from "@/git/query-keys";
import { useCheckoutStatusQuery } from "@/git/use-status-query";
import {
  useHostRuntimeConnection,
  useHostRuntimeConnectionEpoch,
  useHostRuntimeIsConnected,
} from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { Button } from "@/ui/button";
import { Combobox } from "@/widgets/combobox";
import { ToolbarLabelSelectTrigger } from "@/widgets/toolbar-label-trigger";

interface Props {
  serverId: string;
  workspaceId: string;
  cwd: string;
}

export function ComparisonBasePicker(props: Props) {
  const { serverId, workspaceId, cwd } = props;
  const connection = useHostRuntimeConnection(serverId)?.workspaceGit;
  const epoch = useHostRuntimeConnectionEpoch(serverId);
  const connected = useHostRuntimeIsConnected(serverId);
  const { status } = useCheckoutStatusQuery({ serverId, cwd });
  const canWrite = useSessionStore((state) =>
    state.sessions[serverId]?.serverInfo?.permissions?.includes("workspace.write"),
  );
  if (!canWrite || !connected || !connection || !status?.isBySpaceOwnedWorktree) return null;
  return (
    <Picker
      key={JSON.stringify([serverId, epoch, workspaceId, cwd])}
      {...props}
      connection={connection}
      epoch={epoch}
      comparison={status.baseRef}
    />
  );
}

function Picker({
  serverId,
  workspaceId,
  cwd,
  connection,
  epoch,
  comparison,
}: Props & { connection: WorkspaceGitClient; epoch: number; comparison: string }) {
  const { t } = useTranslation();
  const client = useQueryClient();
  const anchor = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);
  const [failed, setFailed] = useState<string | null>(null);
  const saving = useRef(false);
  const active = useRef(true);
  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
    };
  }, []);
  const key = ["workspaceBase", serverId, epoch, workspaceId, cwd, comparison];
  const stored = useFetchQuery({
    dataShape: "value",
    staleTimeMs: 0,
    queryKey: key,
    queryFn: () => connection.getWorkspaceBase(workspaceId, false),
    retry: false,
  });
  const choices = useFetchQuery({
    dataShape: "value",
    staleTimeMs: 0,
    queryKey: [...key, "refs"],
    queryFn: () => connection.getWorkspaceBase(workspaceId, true),
    enabled: open,
    retry: false,
    gcTime: 0,
  });
  const current = stored.data;
  const submit = useCallback(
    async (ref: string) => {
      if (saving.current) return;
      saving.current = true;
      setPending(true);
      setFailed(null);
      try {
        let saved: boolean;
        try {
          const response = await connection.setWorkspaceBase(workspaceId, ref);
          saved = !response.error && response.baseRef === ref;
        } catch {
          // The reply may have been lost after the atomic rename. Never replay a write.
          if (!active.current) return;
          const state = await connection.getWorkspaceBase(workspaceId, false).catch(() => null);
          saved = state?.baseRef === ref && !state.error;
        }
        if (!active.current) return;
        if (saved) {
          setOpen(false);
          void client.invalidateQueries({ queryKey: checkoutStatusQueryKey(serverId, cwd) });
          void client.invalidateQueries({
            queryKey: ["workspaceBase", serverId, epoch, workspaceId, cwd],
          });
        } else setFailed(ref);
      } finally {
        saving.current = false;
        if (active.current) setPending(false);
      }
    },
    [connection, workspaceId, serverId, cwd, epoch, client],
  );
  const handleOpen = useCallback(() => setOpen(true), []);
  const changeOpen = useCallback((next: boolean) => {
    if (!saving.current) {
      setOpen(next);
      setFailed(null);
    }
  }, []);
  const options = useMemo(
    () => (choices.data?.refs ?? []).map((ref) => ({ id: ref, label: ref, disabled: pending })),
    [choices.data, pending],
  );
  const { refetch } = choices;
  const retry = useCallback(() => {
    if (failed) void submit(failed);
    else void refetch();
  }, [failed, submit, refetch]);
  const footer = useMemo(() => {
    if (pending)
      return (
        <div role="status" className="p-2 text-sm">
          {t("comparisonBase.saving")}
        </div>
      );
    if (!failed && !choices.isError && !choices.data?.error) return null;
    return (
      <div className="flex items-center gap-2 p-2 text-sm">
        <span role="alert">
          {failed ? t("comparisonBase.failed") : t("comparisonBase.loadFailed")}
        </span>
        <Button size="xs" variant="outline" onClick={retry}>
          {t("common.actions.retry")}
        </Button>
      </div>
    );
  }, [pending, t, failed, choices.isError, choices.data, retry]);
  if (!current?.baseRefName || current.error) return null;
  const label = t("comparisonBase.label", {
    ref: current.baseRef?.replace(/^refs\/(heads|remotes)\//, "") || current.baseRefName,
  });
  return (
    <div ref={anchor} className="flex min-w-0 shrink">
      <ToolbarLabelSelectTrigger
        testID="changes-base-picker"
        label={label}
        title={current.baseRef || current.baseRefName}
        open={open}
        onPress={handleOpen}
      />
      <Combobox
        anchorRef={anchor}
        open={open}
        onOpenChange={changeOpen}
        value={current.baseRef ?? ""}
        options={options}
        searchable
        searchPlaceholder={t("comparisonBase.search")}
        title={label}
        desktopPlacement="bottom-start"
        desktopMinWidth={300}
        emptyText={choices.isFetching ? t("common.loading") : t("branchSwitcher.empty")}
        keepOpenOnSelect
        onSelect={submit}
        footer={footer}
      />
    </div>
  );
}
