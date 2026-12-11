// Port of archive/expo-app:packages/app/src/components/provider-terminal-integration.tsx: the Terminal tab of a provider's settings sheet; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/provider-diagnostic-sheet.py; edit it directly.
import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import type { TerminalAgentHookProviderId } from "@/protocol/messages";
import { Switch } from "@/ui/switch";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import {
  createTerminalAgentHookPatch,
  isTerminalAgentHookProviderEnabled,
} from "@/settings/terminal-agent-hooks-config";
import { showAlert } from "@/platform/alert";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";

/**
 * The Terminal tab of a provider's detail sheet: how BySpace talks to this
 * agent when it runs in a terminal rather than as a BySpace agent session.
 *
 * The two controls here are deliberately independent. Provider `enabled`
 * decides whether you can start a BySpace agent session with this backend;
 * the hook switch decides whether it reports terminal activity. Turning a
 * provider off must not turn its hook off.
 */

interface ProviderTerminalIntegrationProps {
  serverId: string;
  provider: TerminalAgentHookProviderId;
}

export function ProviderTerminalIntegration({
  serverId,
  provider,
}: ProviderTerminalIntegrationProps) {
  const { t } = useTranslation();
  const { config, patchConfig } = useDaemonConfig(serverId);

  const hookEnabled = isTerminalAgentHookProviderEnabled(config?.terminalAgentHooks, provider);

  const handleHookChange = useCallback(
    (next: boolean) => {
      void patchConfig(createTerminalAgentHookPatch(provider, next)).catch((error) => {
        showAlert(
          t("settings.host.terminalAgentHooks.updateErrorTitle"),
          error instanceof Error ? error.message : String(error),
        );
      });
    },
    [patchConfig, provider, t],
  );

  return (
    <div className="flex flex-col gap-4" data-testid="provider-terminal-integration">
      <div className="flex flex-col gap-2">
        <div className="ml-1 flex flex-col gap-1">
          <span className="text-xs text-muted-foreground">
            {t("settings.host.terminalAgentHooks.sectionTitle")}
          </span>
          <span className="text-xs leading-[normal] text-muted-foreground">
            {t("settings.host.terminalAgentHooks.sectionHint")}
          </span>
        </div>
        <ItemGroup data-testid="provider-terminal-hooks-card">
          <Item variant="outline">
            <ItemContent>
              <ItemTitle>{t("settings.host.terminalAgentHooks.reportTitle")}</ItemTitle>
              <ItemDescription>{t("settings.host.terminalAgentHooks.reportHint")}</ItemDescription>
            </ItemContent>
            <Switch
              checked={hookEnabled}
              disabled={!config}
              onCheckedChange={handleHookChange}
              aria-label={t("settings.host.terminalAgentHooks.reportTitle")}
              data-testid={`provider-terminal-hooks-${provider}-switch`}
            />
          </Item>
        </ItemGroup>
      </div>
    </div>
  );
}
