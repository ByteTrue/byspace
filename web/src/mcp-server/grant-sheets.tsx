import { useCallback, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { MCP_SERVER_PERMISSION_PRESETS, type McpServerPermissionPreset } from "@/protocol/messages";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Alert, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { mcpMutationOptions } from "./host";
import type { McpServerModel } from "./model";
import { CopyBlock, DEFAULT_PRESET, PresetPicker } from "./parts";

export function TokenCreator({
  model,
  defaultName,
  onCreated,
}: {
  model: McpServerModel;
  defaultName: string;
  onCreated?(token: string): void;
}) {
  const { t } = useTranslation();
  const [name, setName] = useState(defaultName);
  const [preset, setPreset] = useState<McpServerPermissionPreset>(DEFAULT_PRESET);
  const create = useMutation({
    ...mcpMutationOptions,
    mutationFn: () =>
      model.createToken({
        label: name.trim() || defaultName,
        permissions: MCP_SERVER_PERMISSION_PRESETS[preset],
      }),
    onSuccess: ({ token }) => onCreated?.(token),
  });
  const { mutate } = create;
  const submit = useCallback(() => mutate(), [mutate]);
  const handleNameChange = useCallback((event: React.ChangeEvent<HTMLInputElement>) => {
    setName(event.target.value);
  }, []);
  if (create.data) {
    return (
      <div className="flex flex-col gap-4">
        <CopyBlock
          label={create.data.credential.label}
          value={create.data.token}
          testID="mcp-server-token-value"
        />
        <Alert>
          <AlertDescription>{t("mcpServer.token.copyNow")}</AlertDescription>
        </Alert>
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-4">
      <label className="flex flex-col gap-1.5">
        <span className="text-sm font-medium">{t("mcpServer.token.name")}</span>
        <Input
          value={name}
          onChange={handleNameChange}
          placeholder={t("mcpServer.token.namePlaceholder")}
          aria-label={t("mcpServer.token.name")}
          data-testid="mcp-server-token-name"
        />
      </label>
      <PresetPicker value={preset} onChange={setPreset} testID="mcp-server-token-preset" />
      {create.error ? (
        <Alert variant="destructive">
          <AlertDescription>
            {t("mcpServer.token.failed", { message: create.error.message })}
          </AlertDescription>
        </Alert>
      ) : null}
      <Button
        type="button"
        variant="default"
        onClick={submit}
        disabled={create.isPending}
        data-testid="mcp-server-token-create"
      >
        {create.isPending ? t("mcpServer.token.create") : t("mcpServer.token.create")}
      </Button>
    </div>
  );
}

export function TokenSheet({
  model,
  visible,
  onClose,
}: {
  model: McpServerModel;
  visible: boolean;
  onClose(): void;
}) {
  const { t } = useTranslation();
  const header = useMemo<SheetHeader>(() => ({ title: t("mcpServer.token.title") }), [t]);
  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={onClose}
      desktopMaxWidth={480}
      testID="mcp-server-token-sheet"
    >
      {visible ? (
        <TokenCreator model={model} defaultName={t("mcpServer.token.namePlaceholder")} />
      ) : null}
    </AdaptiveModalSheet>
  );
}

export function ApprovalCodeSheet({
  model,
  visible,
  onClose,
}: {
  model: McpServerModel;
  visible: boolean;
  onClose(): void;
}) {
  const { t } = useTranslation();
  const header = useMemo<SheetHeader>(() => ({ title: t("mcpServer.code.title") }), [t]);
  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={onClose}
      desktopMaxWidth={440}
      testID="mcp-server-code-sheet"
    >
      {visible ? <ApprovalCodeCreator model={model} /> : null}
    </AdaptiveModalSheet>
  );
}

function ApprovalCodeCreator({ model }: { model: McpServerModel }) {
  const { t } = useTranslation();
  const [preset, setPreset] = useState<McpServerPermissionPreset>(DEFAULT_PRESET);
  const create = useMutation({
    ...mcpMutationOptions,
    mutationFn: () => model.createApprovalCode(MCP_SERVER_PERMISSION_PRESETS[preset]),
  });
  const { mutate } = create;
  const submit = useCallback(() => mutate(), [mutate]);
  return (
    <div className="flex flex-col gap-4">
      <p className="text-sm text-muted-foreground">{t("mcpServer.code.hint")}</p>
      {create.data ? (
        <CopyBlock
          label={t(`mcpServer.presets.${preset}`)}
          value={create.data.code}
          large
          testID="mcp-server-code-value"
        />
      ) : (
        <>
          <PresetPicker value={preset} onChange={setPreset} testID="mcp-server-code-preset" />
          {create.error ? (
            <Alert variant="destructive">
              <AlertDescription>
                {t("mcpServer.code.failed", { message: create.error.message })}
              </AlertDescription>
            </Alert>
          ) : null}
          <Button
            type="button"
            variant="default"
            onClick={submit}
            disabled={create.isPending}
            data-testid="mcp-server-code-create"
          >
            {t("mcpServer.code.create")}
          </Button>
        </>
      )}
    </div>
  );
}
