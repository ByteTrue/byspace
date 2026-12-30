// Progress persists until the browser takes over or the request fails.
import { useEffect, useMemo } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { useToast } from "@/contexts/toast-context";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { useDownloadStore, formatSpeed, formatEta, type Download } from "@/stores/download-store";

const AUTO_DISMISS_DELAY = 3000;
const DOWNLOAD_VARIANTS = { downloading: "default", handedOff: "default", error: "error" } as const;

function getDownloadStatusText(download: Download, t: TFunction): string {
  if (download.status === "downloading") {
    if (download.progress) {
      return `${Math.round(download.progress.percent * 100)}% · ${formatSpeed(download.progress.speed)} · ${formatEta(download.progress.eta)}`;
    }
    return t("common.states.starting");
  }
  if (download.status === "handedOff") return t("common.states.downloadHandedOff");
  return download.message ?? t("common.states.downloadFailed");
}

export function DownloadToast(): null {
  const { t } = useTranslation();
  const toast = useToast();
  const activeDownload = useDownloadStore((state) =>
    state.activeDownloadId ? state.downloads.get(state.activeDownloadId) : undefined,
  );
  const id = activeDownload?.id;
  const status = activeDownload?.status;
  const updateKey = useMemo(() => ({ id, status }), [id, status]);

  useEffect(() => {
    if (!activeDownload) return;
    const pending = activeDownload.status === "downloading";
    toast.show(
      <>
        <div className="font-medium">{activeDownload.fileName}</div>
        <div className="text-muted-foreground">{getDownloadStatusText(activeDownload, t)}</div>
        {activeDownload.retry && (
          <Button variant="outline" size="xs" onClick={activeDownload.retry}>
            {t("common.actions.retry")}
          </Button>
        )}
      </>,
      {
        id: activeDownload.id,
        updateKey,
        testID: "download-toast",
        icon: pending ? <Spinner /> : undefined,
        variant: DOWNLOAD_VARIANTS[activeDownload.status],
        durationMs: pending || activeDownload.retry ? null : AUTO_DISMISS_DELAY,
        onDismiss: () => {
          // Replacing progress with a result must not clear the new record.
          const store = useDownloadStore.getState();
          if (store.downloads.get(activeDownload.id) === activeDownload) {
            store.dismissDownload(activeDownload.id);
          }
        },
      },
    );
  }, [activeDownload, t, toast, updateKey]);

  return null;
}
