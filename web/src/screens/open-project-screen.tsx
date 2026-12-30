import { useProjectPickerHost } from "@/navigation/use-project-picker-host";
// Port of archive/expo-app:packages/app/src/screens/open-project-screen.tsx: the home screen when no workspace is open; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/open-project-screen.py; edit it directly.
import { Item, ItemContent, ItemDescription, ItemMedia, ItemTitle } from "@/ui/item";
import { useCallback, useEffect, useState, type ComponentType } from "react";
import { useTranslation } from "react-i18next";
import { useRouter } from "@/platform/navigation";
import { Plus, FolderOpen, Inbox, Plug, Smartphone } from "lucide-react";
import { BySpaceLogo } from "@/app/byspace-logo";
import { RecentProjects } from "@/add-project-flow/recent-projects";
import { Button } from "@/ui/button";
import { CommunityLinks } from "@/screens/community-links";
import { MenuHeader } from "@/app/menu-header";
import { useOpenAddProject } from "@/hooks/use-open-add-project";
import { useImportSession } from "@/screens/use-import-session";
import { useHostChooser } from "@/hosts/host-chooser";
import { usePanelStore } from "@/stores/panel-store";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useLocalDaemonServerId } from "@/hooks/use-is-local-daemon";
import { PairDeviceModal } from "@/settings/pair-device-modal";
import {
  buildOpenProjectRoute,
  buildNewWorkspaceRoute,
  buildSettingsHostSectionRoute,
} from "@/utils/host-routes";
import { useHosts, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { resolveActiveHostServerId } from "@/types/host-connection";
import { useActiveRefusalHost } from "@/hosts/host-refusal-sheet-state";
import { useLastWorkspaceSelection } from "@/stores/navigation-active-workspace-store";

export function OpenProjectScreen() {
  const { t } = useTranslation();
  const router = useRouter();
  const openDesktopAgentList = usePanelStore((s) => s.openDesktopAgentList);
  const openProjectPicker = useOpenAddProject();
  const importSession = useImportSession();
  const chooseHost = useHostChooser();
  const localServerId = useLocalDaemonServerId();
  const hosts = useHosts();
  const lastWorkspaceSelection = useLastWorkspaceSelection();
  const activeRefusalServerId = resolveActiveHostServerId({
    selectedServerId: lastWorkspaceSelection?.serverId ?? null,
    localServerId,
    hosts,
    orderedHosts: hosts,
  });
  const selected =
    useProjectPickerHost() ?? hosts.find((host) => host.serverId === activeRefusalServerId);
  const online = useHostRuntimeIsConnected(selected?.serverId ?? "");
  useActiveRefusalHost(selected?.serverId ?? null);
  const [isPairDeviceOpen, setIsPairDeviceOpen] = useState(false);

  const isCompactLayout = useIsCompactFormFactor();

  useEffect(() => {
    if (!isCompactLayout) {
      openDesktopAgentList();
    }
  }, [isCompactLayout, openDesktopAgentList]);

  const handleSwitchHost = useCallback(
    () =>
      chooseHost({
        title: t("openProject.recent.switchHost"),
        onChooseHost: (id) => router.replace(buildOpenProjectRoute(id)),
      }),
    [chooseHost, router, t],
  );
  const handleNewWorkspace = useCallback(() => {
    router.push(buildNewWorkspaceRoute({ serverId: selected?.serverId, noProject: true }));
  }, [selected, router]);

  const handleOpenPicker = useCallback(() => {
    void openProjectPicker(selected?.serverId);
  }, [openProjectPicker, selected]);

  const handleOpenPairDevice = useCallback(() => setIsPairDeviceOpen(true), []);
  const handleClosePairDevice = useCallback(() => setIsPairDeviceOpen(false), []);

  const handleOpenProviders = useCallback(() => {
    chooseHost({
      title: "Choose host",
      onChooseHost: (serverId) => {
        router.push(buildSettingsHostSectionRoute(serverId, "providers"));
      },
    });
  }, [chooseHost, router]);

  return (
    <div className="relative flex min-h-0 flex-1 flex-col bg-background select-none">
      <MenuHeader borderless />
      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
        <div className="relative flex flex-1 flex-col items-center justify-start p-6 pt-12 md:justify-center md:pt-6 md:pb-[60px]">
          <div className="mb-5">
            <BySpaceLogo size={52} />
          </div>
          {selected && (
            <>
              <div className="mb-3 flex w-full max-w-[452px] items-center justify-between gap-2">
                <h1 className="truncate text-lg font-semibold">
                  {t("openProject.recent.host", { host: selected.label || selected.serverId })}
                </h1>
                {hosts.length > 1 && (
                  <Button variant="outline" onClick={handleSwitchHost}>
                    {t("openProject.recent.switchHost")}
                  </Button>
                )}
              </div>
              {!online && (
                <p role="status" className="text-sm text-muted-foreground">
                  {t("projectPicker.offline", { host: selected.label || selected.serverId })}
                </p>
              )}
              <RecentProjects key={selected.serverId} serverId={selected.serverId} />
            </>
          )}
          <div className="mt-6 flex w-full max-w-[452px] flex-row flex-wrap justify-start gap-3 md:mt-12">
            <HomeTile
              icon={FolderOpen}
              title={t("openProject.tiles.addProject.title")}
              description={t("openProject.tiles.addProject.description")}
              onPress={handleOpenPicker}
              disabled={!!selected && !online}
              testID="open-project-submit"
              accent
            />
            <HomeTile
              icon={Plus}
              title={t("newWorkspace.title")}
              description={t("newWorkspace.noProject")}
              onPress={handleNewWorkspace}
              testID="open-project-no-project"
            />
            <HomeTile
              icon={Inbox}
              title={t("openProject.tiles.importSession.title")}
              description={t("openProject.tiles.importSession.description")}
              onPress={importSession.open}
              testID="open-project-import-session"
            />
            <HomeTile
              icon={Plug}
              title={t("openProject.tiles.setupProviders.title")}
              description={t("openProject.tiles.setupProviders.description")}
              onPress={handleOpenProviders}
              testID="open-project-setup-providers"
            />
            {localServerId ? (
              <HomeTile
                icon={Smartphone}
                title={t("openProject.tiles.pairDevice.title")}
                description={t("openProject.tiles.pairDevice.description")}
                onPress={handleOpenPairDevice}
                testID="open-project-pair-device"
              />
            ) : null}
          </div>
        </div>
        <div className="mb-[72px] flex shrink-0 flex-row items-center justify-center md:mb-8">
          <CommunityLinks />
        </div>
      </div>
      <PairDeviceModal
        serverId={localServerId ?? ""}
        visible={isPairDeviceOpen}
        onClose={handleClosePairDevice}
        testID="open-project-pair-device-modal"
      />
      {importSession.sheet}
    </div>
  );
}

interface HomeTileProps {
  icon: ComponentType<{ className?: string }>;
  title: string;
  description: string;
  onPress: () => void;
  testID?: string;
  accent?: boolean;
  disabled?: boolean;
}

function HomeTile({
  icon: Icon,
  title,
  description,
  onPress,
  testID,
  accent,
  disabled,
}: HomeTileProps) {
  return (
    <Item asChild variant="outline" className="text-left hover:bg-muted md:w-[220px]">
      <button type="button" disabled={disabled} onClick={onPress} data-testid={testID}>
        <ItemMedia variant="icon" className={accent ? "text-primary" : undefined}>
          <Icon />
        </ItemMedia>
        <ItemContent>
          <ItemTitle>{title}</ItemTitle>
          <ItemDescription>{description}</ItemDescription>
        </ItemContent>
      </button>
    </Item>
  );
}
