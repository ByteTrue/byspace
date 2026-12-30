import { useCallback, useEffect, useImperativeHandle, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { useBlocker, type BlockerFunction } from "react-router";
import {
  confirmDialog,
  getPendingConfirmDialog,
  type ConfirmDialogInput,
} from "@/utils/confirm-dialog";
import type { AgentProfileFormModel } from "../internal/profile-form-model";

export type ProfileModelRef = RefObject<AgentProfileFormModel | null>;

// A delayed copy must not replace a different editor or a newer draft.
export function useProfileTransition(modelRef: ProfileModelRef) {
  const { t } = useTranslation();
  return useCallback(
    async (action: (unchanged: () => boolean) => void) => {
      const model = modelRef.current;
      const revision = model?.getState().draftRevision;
      const unchanged = () =>
        modelRef.current === model &&
        model?.getState().draftRevision === revision &&
        !model?.getState().isSubmitting;
      if (model && !(await confirmProfileDiscard(model, t))) return;
      if (unchanged()) action(unchanged);
    },
    [modelRef, t],
  );
}

export async function confirmProfileAction(input: ConfirmDialogInput): Promise<boolean> {
  if (getPendingConfirmDialog()) return false;
  const previous = document.activeElement;
  const confirmed = await confirmDialog(input);
  if (!confirmed && previous instanceof HTMLElement) {
    window.requestAnimationFrame(() => {
      if (previous.isConnected) previous.focus({ preventScroll: true });
    });
  }
  return confirmed;
}

async function confirmProfileDiscard(
  model: AgentProfileFormModel,
  t: ReturnType<typeof useTranslation>["t"],
) {
  const { name, isDirty, isSubmitting } = model.getState();
  if (isSubmitting || !isDirty) return !isSubmitting;
  return confirmProfileAction({
    title: t("workspace.fileActions.confirmRevert.title"),
    message: t("workspace.fileActions.confirmRevert.message", {
      name: name.trim() || t("settings.host.agentProfiles.untitledTitle"),
    }),
    confirmLabel: t("workspace.fileActions.confirmRevert.confirm"),
    cancelLabel: t("common.actions.cancel"),
    destructive: true,
  });
}

export function ProfileRouteGuard({
  model,
  modelRef,
}: {
  model: AgentProfileFormModel;
  modelRef?: ProfileModelRef;
}) {
  useImperativeHandle(modelRef, () => model, [model]);
  const { t } = useTranslation();
  const shouldBlock = useCallback<BlockerFunction>(
    ({ currentLocation, nextLocation }) => {
      const { isDirty, isSubmitting } = model.getState();
      return currentLocation.pathname !== nextLocation.pathname && (isDirty || isSubmitting);
    },
    [model],
  );
  const blocker = useBlocker(shouldBlock);
  useEffect(() => {
    if (blocker.state !== "blocked") return;
    const { isSubmitting, draftRevision } = model.getState();
    if (isSubmitting) {
      blocker.reset();
      return;
    }
    let active = true;
    void confirmProfileDiscard(model, t).then((confirmed) => {
      if (!active) return;
      const current = model.getState();
      if (confirmed && !current.isSubmitting && current.draftRevision === draftRevision) {
        return blocker.proceed();
      }
      return blocker.reset();
    });
    return () => {
      active = false;
    };
  }, [blocker, model, t]);
  return null;
}
