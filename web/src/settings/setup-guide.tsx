import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Plus } from "lucide-react";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useOpenAddProject } from "@/hooks/use-open-add-project";
import { useAddProjectFlowStore } from "@/add-project-flow/add-project-flow-store";
import { useAppSettings, type AppSettings } from "@/hooks/use-settings";
import { useLocalDaemonServerIdState } from "@/hooks/use-is-local-daemon";
import storage from "@/platform/local-storage-async";
import { useHosts, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { ProviderList } from "@/provider-settings/provider-list";
import { ProviderDetailSheet } from "@/provider-settings/provider-detail-sheet";
import { SettingsRow } from "@/components/settings";
import { Button } from "@/ui/button";
import { Dialog, DialogContent, DialogTitle, DialogDescription } from "@/ui/dialog";
import { ThemePicker } from "./appearance/theme-picker";
import { HostToolsPage } from "./host-page";
import { PairDeviceModal } from "./pair-device-modal";

const completedKey = "@byspace:setup-completed";
const steps = ["appearance", "providers", "projects", "orchestration", "mobile"] as const;

function useSetupHost() {
  const local = useLocalDaemonServerIdState();
  const hosts = useHosts();
  return local.status === "resolved" ? (local.serverId ?? hosts[0]?.serverId) : undefined;
}

export function SetupRow() {
  const { t } = useTranslation();
  const host = useSetupHost();
  const [target, setTarget] = useState<string>();
  const open = useCallback(() => setTarget(host), [host]);
  const close = useCallback(() => setTarget(undefined), []);
  return (
    <>
      <SettingsRow label={t("onboarding.setup.label")} hint={t("onboarding.setup.description")}>
        <Button disabled={!host} variant="secondary" className="rounded-full" onClick={open}>
          {t("onboarding.setup.show")}
        </Button>
      </SettingsRow>
      {target ? <SetupGuide serverId={target} onClose={close} /> : null}
    </>
  );
}

export function LauncherSetup() {
  const host = useSetupHost();
  return host ? <FirstVisit key={host} serverId={host} /> : null;
}

function FirstVisit({ serverId }: { serverId: string }) {
  const connected = useHostRuntimeIsConnected(serverId);
  const hydrated = useSessionStore((state) => state.sessions[serverId]?.hasHydratedWorkspaces);
  const hasProjects = useSessionStore((state) => Boolean(state.sessions[serverId]?.projects.size));
  const decided = useRef(false);
  const [open, setOpen] = useState(false);
  const close = useCallback(() => setOpen(false), []);
  useEffect(() => {
    if (decided.current || !connected || !hydrated) return;
    let cancelled = false;
    async function decide() {
      try {
        const completed = await storage.getItem(completedKey);
        if (!cancelled) setOpen(!completed && !hasProjects);
      } catch {
        // Unreadable storage should never lock someone into the welcome guide.
      } finally {
        if (!cancelled) decided.current = true;
      }
    }
    void decide();
    return () => {
      cancelled = true;
    };
  }, [connected, hydrated, hasProjects]);
  return open ? <SetupGuide serverId={serverId} onClose={close} /> : null;
}

function SetupGuide({ serverId, onClose }: { serverId: string; onClose: () => void }) {
  const { t } = useTranslation();
  const compact = useIsCompactFormFactor();
  const [count] = useState(compact ? 4 : 5);
  const [index, setIndex] = useState(0);
  const step = steps[index];
  const { settings, updateSettings } = useAppSettings();
  const changeTheme = useCallback(
    (theme: AppSettings["theme"]) => void updateSettings({ theme }),
    [updateSettings],
  );
  const adding = useAddProjectFlowStore((state) => Boolean(state.request));
  const [provider, setProvider] = useState<string>();
  const target = useMemo(() => (provider ? { provider, serverId } : null), [provider, serverId]);
  const closeProvider = useCallback(() => setProvider(undefined), []);
  const [pairing, setPairing] = useState(false);
  const pair = useCallback(() => setPairing(true), []);
  const closePair = useCallback(() => setPairing(false), []);
  const finish = useCallback(() => {
    void storage
      .setItem(completedKey, new Date().toISOString())
      .catch(() => console.warn("Could not save setup completion"));
    onClose();
  }, [onClose]);
  const advance = useCallback(
    () => (index === count - 1 ? finish() : setIndex(index + 1)),
    [index, count, finish],
  );
  const back = useCallback(() => setIndex(index - 1), [index]);
  const select = useCallback(
    (event: React.MouseEvent<HTMLButtonElement>) => setIndex(Number(event.currentTarget.value)),
    [],
  );
  const changeOpen = useCallback(
    (open: boolean) => {
      if (!open) finish();
    },
    [finish],
  );
  return (
    <>
      <Dialog open={!adding && !pairing && !provider} onOpenChange={changeOpen}>
        <DialogContent
          data-testid="onboarding-modal"
          className="flex h-[92dvh] max-w-full gap-0 overflow-hidden rounded-t-2xl rounded-b-none p-0 max-sm:top-auto max-sm:bottom-0 max-sm:translate-y-0 sm:h-[min(640px,90dvh)] sm:max-w-[min(880px,95vw)] sm:rounded-xl"
        >
          {!compact && (
            <nav className="w-[200px] shrink-0 bg-muted/40 p-3">
              <div className="mb-3 px-3 py-2 font-medium">BySpace</div>
              {steps.slice(0, count).map((item, i) => (
                <Button
                  key={item}
                  variant="ghost"
                  onClick={select}
                  value={i}
                  aria-current={index === i ? "step" : undefined}
                  className="mb-1 w-full justify-start rounded-full text-muted-foreground aria-[current=step]:text-foreground aria-[current=step]:bg-muted"
                >
                  <span
                    className={
                      i <= index
                        ? "grid size-5 place-items-center rounded-full bg-primary text-xs text-primary-foreground"
                        : "grid size-5 place-items-center text-xs"
                    }
                  >
                    {i < index ? "✓" : i + 1}
                  </span>
                  {t(`onboarding.setup.${item}.label`)}
                </Button>
              ))}
            </nav>
          )}
          <div className="flex min-w-0 flex-1 flex-col">
            <header className="space-y-2 p-6 pr-12">
              {compact && (
                <div className="mb-6 border-b pb-5 pt-3 text-xs text-muted-foreground">
                  BySpace · {t("onboarding.setup.counter", { current: index + 1, total: count })}
                </div>
              )}
              <DialogTitle>{t(`onboarding.setup.${step}.title`)}</DialogTitle>
              <DialogDescription>{t(`onboarding.setup.${step}.description`)}</DialogDescription>
            </header>
            <div
              key={step}
              className="min-h-0 flex-1 overflow-y-auto px-6 pb-4 [&>[data-testid=theme-picker-card]]:border-0 [&>[data-testid=theme-picker-card]]:p-0"
            >
              {step === "appearance" && (
                <ThemePicker value={settings.theme} onChange={changeTheme} />
              )}
              {step === "providers" && (
                <ProviderList serverId={serverId} onSelectProvider={setProvider} />
              )}
              {step === "projects" && <SetupProjects serverId={serverId} />}
              {step === "orchestration" && <HostToolsPage serverId={serverId} />}
              {step === "mobile" && (
                <Button variant="outline" onClick={pair}>
                  {t("settings.host.pairDevices.rowTitle")}
                </Button>
              )}
            </div>
            <footer className="flex items-center justify-end gap-2 border-t px-6 py-3 max-sm:[&_button]:h-11">
              {index < count - 1 && (
                <Button className="mr-auto rounded-full" variant="outline" onClick={finish}>
                  {t("onboarding.setup.skip")}
                </Button>
              )}
              {index > 0 && (
                <Button className="rounded-full" variant="secondary" onClick={back}>
                  {t("common.actions.back")}
                </Button>
              )}
              <Button className="rounded-full" onClick={advance}>
                {index === count - 1 ? t("onboarding.setup.finish") : t("onboarding.setup.next")}
              </Button>
            </footer>
          </div>
        </DialogContent>
      </Dialog>
      {provider && <ProviderDetailSheet target={target} onClose={closeProvider} />}
      {pairing && <PairDeviceModal serverId={serverId} visible onClose={closePair} />}
    </>
  );
}

function SetupProjects({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const projects = useSessionStore((state) => state.sessions[serverId]?.projects);
  const add = useOpenAddProject();
  const addProject = useCallback(() => add(serverId), [add, serverId]);
  return (
    <>
      <Button variant="outline" onClick={addProject}>
        <Plus />
        {t("onboarding.setup.add")}
      </Button>
      {Array.from(projects?.values() ?? []).map((project) => (
        <div key={project.projectId} className="mt-3 truncate rounded-lg border p-3">
          {project.projectCustomName || project.projectDisplayName}
        </div>
      ))}
    </>
  );
}
