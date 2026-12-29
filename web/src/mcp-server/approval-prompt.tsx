import { useCallback, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  MCP_SERVER_PERMISSION_PRESETS,
  type McpServerApproval,
  type McpServerPermissionPreset,
} from "@/protocol/messages";
import { Item, ItemContent, ItemTitle } from "@/ui/item";
import { Alert, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { useHosts } from "@/runtime/host-runtime";
import { mcpMutationOptions, mcpServerModelFor, useMcpServer } from "./host";
import type { McpServerModel } from "./model";
import { DEFAULT_PRESET, PresetPicker } from "./parts";

type Decision = { kind: "approve"; preset: McpServerPermissionPreset } | { kind: "deny" };

export function ApprovalSheet({
  model,
  approval,
  hostLabel,
}: {
  model: McpServerModel;
  approval: McpServerApproval;
  hostLabel: string;
}) {
  const { t } = useTranslation();
  const [preset, setPreset] = useState<McpServerPermissionPreset>(DEFAULT_PRESET);
  const decide = useMutation({
    ...mcpMutationOptions,
    mutationFn: (decision: Decision) =>
      decision.kind === "approve"
        ? model.approve(approval.id, MCP_SERVER_PERMISSION_PRESETS[decision.preset])
        : model.deny(approval.id),
  });
  const { mutate } = decide;
  const approve = useCallback(() => mutate({ kind: "approve", preset }), [mutate, preset]);
  const deny = useCallback(() => mutate({ kind: "deny" }), [mutate]);
  const later = useCallback(() => model.dismissPrompt(approval.id), [approval.id, model]);
  const header = useMemo<SheetHeader>(() => ({ title: t("mcpServer.approval.title") }), [t]);
  const description = t("mcpServer.approval.description", {
    app: approval.clientName,
    host: hostLabel,
  });
  const denyButton = useMemo(
    () => (
      <Button
        type="button"
        variant="secondary"
        className="flex-1"
        onClick={deny}
        disabled={decide.isPending}
        data-testid="mcp-server-approval-deny"
      >
        {t("mcpServer.approval.deny")}
      </Button>
    ),
    [decide.isPending, deny, t],
  );
  const approveButton = useMemo(
    () => (
      <Button
        type="button"
        variant="default"
        className="flex-1"
        onClick={approve}
        disabled={decide.isPending}
        data-testid="mcp-server-approval-approve"
      >
        {t("mcpServer.approval.approve")}
      </Button>
    ),
    [approve, decide.isPending, t],
  );
  const redirectDetail = useMemo(
    () => (
      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("mcpServer.approval.returnsTo")}</ItemTitle>
          <span className="text-sm" data-testid="mcp-server-approval-redirect">
            {approval.redirectHost}
          </span>
        </ItemContent>
      </Item>
    ),
    [approval.redirectHost, t],
  );
  return (
    <AdaptiveModalSheet
      header={header}
      visible
      onClose={later}
      desktopMaxWidth={440}
      testID="mcp-server-approval"
    >
      <div className="flex flex-col gap-4">
        <p className="text-sm">{description}</p>
        {redirectDetail}
        <div className="flex flex-col items-center gap-1">
          <span
            className="font-mono text-2xl font-medium tracking-wider"
            data-testid="mcp-server-approval-code"
          >
            {approval.verificationCode}
          </span>
          <span className="text-center text-sm text-muted-foreground">
            {t("mcpServer.approval.codeHint")}
          </span>
        </div>
        <PresetPicker value={preset} onChange={setPreset} testID="mcp-server-approval-preset" />
        {decide.error ? (
          <Alert variant="destructive">
            <AlertDescription>
              {t("mcpServer.approval.failed", { message: decide.error.message })}
            </AlertDescription>
          </Alert>
        ) : null}
        <div className="flex gap-3">
          {denyButton}
          {approveButton}
        </div>
      </div>
    </AdaptiveModalSheet>
  );
}

function HostApprovalPrompt({ serverId, hostLabel }: { serverId: string; hostLabel: string }) {
  const model = mcpServerModelFor(serverId);
  const state = useMcpServer(model);
  if (state.host !== "online" || !state.prompt) return null;
  return (
    <ApprovalSheet
      key={JSON.stringify([state.revision, state.prompt.id])}
      model={model}
      approval={state.prompt}
      hostLabel={hostLabel}
    />
  );
}

export function McpServerApprovalPrompts() {
  const hosts = useHosts();
  return (
    <>
      {hosts.map((host) => (
        <HostApprovalPrompt key={host.serverId} serverId={host.serverId} hostLabel={host.label} />
      ))}
    </>
  );
}
