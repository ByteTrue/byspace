import { useCallback, useMemo, type ReactElement } from "react";
import { Copy, Trash2 } from "lucide-react";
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
import {
  useAgentProfileFormSession,
  type AgentProfileFormSession,
} from "@/agent-profiles/internal/use-profile-form-model";
import { AgentProfileFormFields } from "./agent-profile-form-fields";

interface AgentProfileEditModalProps {
  serverId: string;
  visible: boolean;
  mode: "create" | "edit";
  profile?: AgentProfile;
  seed?: AgentProfileSeed;
  onClose: () => void;
  onSave: (value: AgentProfileValue) => Promise<void>;
  onRemove?: (profileId: string) => void;
}

// The picker opens this modal on demand. Settings owns its session above both presentations.
export function AgentProfileEditModal(props: AgentProfileEditModalProps): ReactElement | null {
  if (!props.visible) return null;
  return <StandaloneProfileModal key={props.profile?.id ?? "create"} {...props} />;
}

function StandaloneProfileModal(props: AgentProfileEditModalProps): ReactElement {
  const session = useAgentProfileFormSession(props);
  return <AgentProfileModal {...props} session={session} />;
}

type AgentProfileModalProps = Omit<AgentProfileEditModalProps, "seed" | "onSave"> & {
  session: AgentProfileFormSession;
  canWrite?: boolean;
  status?: string;
  onDuplicate?: (profileId: string) => void;
};

export function AgentProfileModal({
  serverId,
  visible,
  mode,
  profile,
  onClose,
  onRemove,
  session,
  canWrite = true,
  status,
  onDuplicate,
}: AgentProfileModalProps): ReactElement {
  const { t } = useTranslation();
  const isCompact = useIsCompactFormFactor();
  const controlSize = isCompact ? "md" : "sm";
  const buttonSize = isCompact ? "default" : "sm";
  const isEditing = mode === "edit";
  const { model, state, save } = session;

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

  const handleDuplicate = useCallback(() => {
    if (profile) onDuplicate?.(profile.id);
  }, [onDuplicate, profile]);

  const footer = useMemo(
    () => (
      <div className="flex flex-row flex-wrap items-center justify-between gap-2">
        <div className="flex flex-row items-center">
          {profile && onDuplicate ? (
            <Button
              variant="outline"
              size={buttonSize}
              onClick={handleDuplicate}
              disabled={state.isSubmitting}
              data-testid="agent-profile-modal-duplicate"
            >
              <Copy />
              {t("settings.host.agentProfiles.duplicate")}
            </Button>
          ) : null}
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
            disabled={!canWrite || !state.canSubmit || state.isSubmitting}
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
      canWrite,
      onDuplicate,
      profile,
      handleClose,
      handleDuplicate,
      handleRemove,
      handleSubmit,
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
      {status ? (
        <p role="status" className="mb-3 text-sm">
          {status}
        </p>
      ) : null}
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
