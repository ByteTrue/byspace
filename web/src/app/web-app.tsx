import { useMemo, createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { useStableEvent } from "@/lib/use-stable-event";
import { useTranslation } from "react-i18next";
import { useToast } from "@/contexts/toast-context";
import { Button } from "@/ui/button";
import { Item, ItemContent, ItemDescription, ItemTitle } from "@/ui/item";

type InstallPrompt = Event & { prompt(): Promise<unknown> };
const WebAppContext = createContext<{ online: boolean; install: (() => Promise<void>) | null }>({
  online: true,
  install: null,
});

export function WebAppProvider({ children }: { children: ReactNode }) {
  const { t } = useTranslation();
  const toast = useToast();
  const [online, setOnline] = useState(() => navigator.onLine);
  const [prompt, setPrompt] = useState<InstallPrompt | null>(null);
  useEffect(() => {
    const onlineChanged = () => setOnline(navigator.onLine);
    const available = (event: Event) => {
      if (
        !("prompt" in event) ||
        typeof event.prompt !== "function" ||
        window.matchMedia("(display-mode: standalone)").matches
      )
        return;
      event.preventDefault();
      setPrompt(event as InstallPrompt);
    };
    const installed = () => setPrompt(null);
    window.addEventListener("beforeinstallprompt", available);
    window.addEventListener("appinstalled", installed);
    window.addEventListener("online", onlineChanged);
    window.addEventListener("offline", onlineChanged);
    return () => {
      window.removeEventListener("beforeinstallprompt", available);
      window.removeEventListener("appinstalled", installed);
      window.removeEventListener("online", onlineChanged);
      window.removeEventListener("offline", onlineChanged);
    };
  }, []);
  useEffect(() => {
    if (online) return;
    toast.show(t("settings.about.webOffline"), {
      id: "web-offline",
      variant: "warning",
      durationMs: null,
    });
    return () => toast.dismiss("web-offline");
  }, [online, t, toast]);
  const value = useMemo(() => {
    async function install() {
      setPrompt(null);
      try {
        await prompt?.prompt();
      } catch {
        toast.error(t("settings.about.installFailed"));
      }
    }
    return { online, install: prompt ? install : null };
  }, [online, prompt, t, toast]);
  return <WebAppContext.Provider value={value}>{children}</WebAppContext.Provider>;
}

// Vite fingerprints the entry module. Compare the current document with a fresh
// index, without executing it, caching bundles, or refreshing an active draft.
export function webEntryChanged(current: ParentNode, html: string): boolean {
  const incoming = document.createElement("template");
  incoming.innerHTML = html;
  const selector = 'script[type="module"][src]';
  const before = current.querySelector(selector)?.getAttribute("src");
  const after = incoming.content.querySelector(selector)?.getAttribute("src");
  if (!before || !after) throw new Error("Missing web entry");
  return before !== after;
}

export function WebAppActions() {
  const { t } = useTranslation();
  const { online, install } = useContext(WebAppContext);
  const [status, setStatus] = useState<"idle" | "checking" | "current" | "available" | "failed">(
    "idle",
  );
  const check = useStableEvent(async () => {
    if (status === "available") {
      window.location.reload();
      return;
    }
    setStatus("checking");
    try {
      const response = await fetch("/", {
        cache: "no-store",
        redirect: "error",
        signal: AbortSignal.timeout(10000),
      });
      if (!response.ok) throw new Error(response.statusText);
      setStatus(webEntryChanged(document, await response.text()) ? "available" : "current");
    } catch {
      setStatus("failed");
    }
  });
  return (
    <>
      {install && (
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.about.installWebApp")}</ItemTitle>
          </ItemContent>
          <Button variant="secondary" size="sm" disabled={!online} onClick={install}>
            {t("settings.about.installAction")}
          </Button>
        </Item>
      )}
      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.about.webTitle")}</ItemTitle>
          <ItemDescription aria-live="polite">
            {online ? t(`settings.about.webUpdate.${status}`) : t("settings.about.webOffline")}
          </ItemDescription>
        </ItemContent>
        <Button
          variant="secondary"
          size="sm"
          disabled={!online || status === "checking"}
          onClick={check}
        >
          {status === "available" ? t("settings.about.reload") : t("settings.about.checkWeb")}
        </Button>
      </Item>
    </>
  );
}
