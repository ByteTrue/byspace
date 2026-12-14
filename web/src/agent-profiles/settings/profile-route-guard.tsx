import { useCallback, useEffect } from "react";
import { useTranslation } from "react-i18next";
import { useBlocker, type BlockerFunction } from "react-router";
import { confirmDialog } from "@/utils/confirm-dialog";
import type { AgentProfileFormModel } from "../internal/profile-form-model";

export function ProfileRouteGuard({ model }: { model: AgentProfileFormModel }) {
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
    const { name, isSubmitting, draftRevision } = model.getState();
    if (isSubmitting) {
      blocker.reset();
      return;
    }
    let active = true;
    void confirmDialog({
      title: t("workspace.fileActions.confirmRevert.title"),
      message: t("workspace.fileActions.confirmRevert.message", {
        name: name.trim() || t("settings.host.agentProfiles.untitledTitle"),
      }),
      confirmLabel: t("workspace.fileActions.confirmRevert.confirm"),
      cancelLabel: t("common.actions.cancel"),
      destructive: true,
    }).then((confirmed) => {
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
