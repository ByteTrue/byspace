import { useCallback, useMemo, type ReactElement } from "react";
import { Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { AgentProfile } from "@/protocol/messages";
import { useIsCompactFormFactor } from "@/constants/layout";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { AdaptiveModalSheet } from "@/widgets/adaptive-modal-sheet";
import type {
  AgentProfileSeed,
  AgentProfileValue,
} from "@/agent-profiles/internal/profile-form-model";
import { useAgentProfileFormSession } from "@/agent-profiles/internal/use-profile-form-model";
import { type ProfileModelRef, ProfileRouteGuard } from "./profile-route-guard";
import { AgentProfileFormFields } from "./agent-profile-form-fields";

interface AgentProfileEditModalProps {
  serverId: string;
  visible: boolean;
  modelRef?: ProfileModelRef;
  mode: "create" | "edit";
  profile?: AgentProfile;
  seed?: AgentProfileSeed;
  onClose: () => void;
  onSave: (value: AgentProfileValue) => Promise<void>;
  onRemove?: (profileId: string) => void;
}

export function AgentProfileEditModal({
  serverId,
  visible,
  modelRef,
  mode,
  profile,
  seed,
  onClose,
  onSave,
  onRemove,
}: AgentProfileEditModalProps): ReactElement {
  const { t } = useTranslation();
  const isCompact = useIsCompactFormFactor();
  const controlSize = isCompact ? "md" : "sm";
  const buttonSize = isCompact ? "default" : "sm";
  const isEditing = mode === "edit";

  const { model, state, save } = useAgentProfileFormSession({
    serverId,
    visible,
    mode,
    profile,
    seed,
    onSave,
  });

  const handleClose = useCallback(() => {
    if (state.isSubmitting) {
      return;
    }
    onClose();
  }, [onClose, state.isSubmitting]);

  const handleSubmit = useCallback(() => {
    void save();
  }, [save]);

  const canRemove = Boolean(isEditing && profile && onRemove);

  const handleRemove = useCallback(() => {
    if (!profile || !onRemove) {
      return;
    }
    onRemove(profile.id);
  }, [onRemove, profile]);

  const footer = useMemo(
    () => (
      <div className="flex flex-row items-center justify-between gap-2">
        <div className="flex flex-row items-center">
          {canRemove ? (
            <Button
              variant="outline"
              size={buttonSize}
              onClick={handleRemove}
              disabled={state.isSubmitting}
              aria-label={t("settings.host.agentProfiles.removeProfileLabel", {
                name: profile?.name ?? "",
              })}
              data-testid="agent-profile-modal-remove-button"
              className="text-destructive hover:text-destructive"
            >
              <Trash2 />
              {t("settings.host.agentProfiles.remove")}
            </Button>
          ) : null}
        </div>
        <div className="flex flex-row items-center justify-end gap-2">
          <Button
            variant="outline"
            size={buttonSize}
            onClick={handleClose}
            disabled={state.isSubmitting}
            data-testid="agent-profile-cancel-button"
          >
            {t("common.actions.cancel")}
          </Button>
          <Button
            size={buttonSize}
            onClick={handleSubmit}
            disabled={!state.canSubmit || state.isSubmitting}
            data-testid="agent-profile-save-button"
          >
            {state.isSubmitting ? <Spinner className="size-3.5" /> : null}
            {t("settings.host.agentProfiles.save")}
          </Button>
        </div>
      </div>
    ),
    [
      buttonSize,
      canRemove,
      handleClose,
      handleRemove,
      handleSubmit,
      profile?.name,
      state.canSubmit,
      state.isSubmitting,
      t,
    ],
  );

  return (
    <AdaptiveModalSheet
      visible={visible}
      onClose={handleClose}
      title={
        isEditing
          ? t("settings.host.agentProfiles.editTitle")
          : t("settings.host.agentProfiles.addTitle")
      }
      desktopMaxWidth={440}
      dismissable={!state.isSubmitting}
      scrollable
      footer={footer}
      testID="agent-profile-edit-modal"
      closeTestID="agent-profile-close"
    >
      {modelRef ? <ProfileRouteGuard model={model} modelRef={modelRef} /> : null}
      <AgentProfileFormFields
        serverId={serverId}
        model={model}
        state={state}
        controlSize={controlSize}
        collapsibleDefaults={mode === "create"}
      />
    </AdaptiveModalSheet>
  );
}
