import { useCallback, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast as sonnerToast } from "sonner";
import type { MutableDaemonConfig, MutableDaemonConfigPatch } from "@/protocol/messages";
import { Button } from "@/ui/button";
import { useToast } from "@/contexts/toast-context";
import { toggleShownModel } from "./shown-models";

const RESET_UNDO_WINDOW_MS = 6000;

export interface ShownModelsEditor {
  /** The models pickers show first, including a change still being saved. */
  shownModels: readonly string[];
  toggle: (modelId: string) => void;
  reset: () => void;
  /** Changes when the list is replaced as a whole (reset, undo), so the page can re-sort it. */
  revision: number;
}

function ShownResetToast({
  label,
  undoLabel,
  previous,
  onRestore,
}: {
  label: string;
  undoLabel: string;
  previous: readonly string[];
  onRestore: (previous: readonly string[]) => void;
}) {
  const handleUndo = useCallback(() => {
    onRestore(previous);
  }, [onRestore, previous]);

  return (
    <div
      className="flex flex-wrap items-center gap-3 rounded-lg border bg-popover px-3 py-2 text-sm text-popover-foreground shadow-md"
      data-testid="provider-shown-reset-toast"
    >
      <span className="min-w-0 flex-1">{label}</span>
      <Button size="sm" type="button" onClick={handleUndo} data-testid="provider-shown-reset-undo">
        {undoLabel}
      </Button>
    </div>
  );
}

/**
 * Edits one provider's shown models. A check shows at once and is saved in the background; a
 * failed save puts the last saved list back and says so. Reset can be undone from its toast.
 */
export function useShownModelsEditor(input: {
  provider: string;
  config: MutableDaemonConfig | null;
  patchConfig: (patch: MutableDaemonConfigPatch) => Promise<unknown>;
}): ShownModelsEditor {
  const { provider, config, patchConfig } = input;
  const { t } = useTranslation();
  const toast = useToast();
  const [pending, setPending] = useState<readonly string[] | null>(null);
  const [revision, setRevision] = useState(0);
  const saved = config?.providers?.[provider]?.shownModels;
  const shownModels = useMemo(() => pending ?? saved ?? [], [pending, saved]);

  const save = useCallback(
    (next: readonly string[]) => {
      setPending(next);
      const settle = () => setPending((current) => (current === next ? null : current));
      void patchConfig({ providers: { [provider]: { shownModels: [...next] } } }).then(
        settle,
        (error: unknown) => {
          settle();
          toast.error(
            error instanceof Error && error.message
              ? error.message
              : t("settings.providers.models.failedToSaveShown"),
          );
        },
      );
    },
    [patchConfig, provider, t, toast],
  );

  const toggle = useCallback(
    (modelId: string) => save(toggleShownModel(shownModels, modelId)),
    [save, shownModels],
  );

  const dismissResetToast = useRef<() => void>(() => {});
  const restore = useCallback(
    (previous: readonly string[]) => {
      dismissResetToast.current();
      save(previous);
      setRevision((value) => value + 1);
    },
    [save],
  );

  const reset = useCallback(() => {
    const previous = shownModels;
    save([]);
    setRevision((value) => value + 1);
    const id = sonnerToast.custom(
      () => (
        <ShownResetToast
          label={t("settings.providers.models.shownReset")}
          undoLabel={t("modelSelector.undo")}
          previous={previous}
          onRestore={restore}
        />
      ),
      { duration: RESET_UNDO_WINDOW_MS },
    );
    dismissResetToast.current = () => {
      sonnerToast.dismiss(id);
    };
  }, [restore, save, shownModels, t]);

  return { shownModels, toggle, reset, revision };
}
