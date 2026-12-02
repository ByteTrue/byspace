import { useCallback, useEffect, useMemo, useRef, useState, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import type { AgentProfile } from "@/protocol/messages";
import { useToast } from "@/contexts/toast-context";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { Button } from "@/ui/button";
import { confirmDialog } from "@/utils/confirm-dialog";
import { toErrorMessage } from "@/lib/error-messages";
import { generateAgentProfileId } from "@/agent-profiles/internal/profile-id";
import {
  buildInstantAgentProfile,
  type AgentProfileSeed,
  type AgentProfileValue,
} from "@/agent-profiles/internal/profile-form-model";
import {
  removeAgentProfileById,
  useAgentProfiles,
} from "@/agent-profiles/internal/use-agent-profiles";
import { AgentProfileEditModal } from "@/agent-profiles/settings/agent-profile-edit-modal";

const PROFILE_SAVED_TOAST_DURATION_MS = 6000;

function createAgentProfileRecord(value: AgentProfileValue): AgentProfile {
  return { id: generateAgentProfileId(), ...value };
}
const PROFILE_SAVED_TOAST_ID = "model-profile-created-toast";
const PROFILE_SAVED_TOAST_OPTIONS = {
  id: PROFILE_SAVED_TOAST_ID,
  variant: "success" as const,
  durationMs: PROFILE_SAVED_TOAST_DURATION_MS,
  testID: PROFILE_SAVED_TOAST_ID,
};

function ProfileSavedToastContent({
  profile,
  onEditProfile,
  onUndoProfile,
}: {
  profile: AgentProfile;
  onEditProfile: (profile: AgentProfile) => void;
  onUndoProfile: (profileId: string) => void;
}): ReactElement {
  const { t } = useTranslation();
  const handleEdit = useCallback(() => {
    onEditProfile(profile);
  }, [onEditProfile, profile]);
  const handleUndo = useCallback(() => {
    onUndoProfile(profile.id);
  }, [onUndoProfile, profile.id]);
  return (
    <div className="flex max-w-full flex-row items-center gap-3">
      <span className="shrink truncate text-sm text-foreground">
        {t("modelSelector.profileSaved", { name: profile.name })}
      </span>
      <div className="flex shrink-0 flex-row items-center gap-1.5">
        <Button
          variant="secondary"
          size="xs"
          onClick={handleEdit}
          aria-label={t("modelSelector.editProfileLabel", { name: profile.name })}
          data-testid="model-profile-created-edit"
        >
          {t("modelSelector.editProfiles")}
        </Button>
        <Button
          variant="outline"
          size="xs"
          onClick={handleUndo}
          aria-label={t("modelSelector.undoProfileSave")}
          data-testid="model-profile-created-undo"
        >
          {t("modelSelector.undo")}
        </Button>
      </div>
    </div>
  );
}

export interface AgentProfileEditorControls {
  /** Save a profile immediately from a model row with defaults and show an Edit/Undo toast. */
  quickCreateFromModel: (seed: AgentProfileSeed) => Promise<AgentProfile | null>;
  /** Undo an instant creation without a confirmation prompt. */
  undoCreate: (profileId: string) => Promise<void>;
  /** Open the create form pre-filled with provider, model, and suggested name. */
  openCreateFromModel: (seed: AgentProfileSeed) => void;
  /** Open the edit form for one profile. */
  openEdit: (profileId: string) => void;
  /** Render once where a sheet can portal; it self-hides until opened. */
  element: ReactElement | null;
}

type EditorRequest =
  | { mode: "create"; seed?: AgentProfileSeed }
  | { mode: "edit"; profile: AgentProfile };

/**
 * The model chooser's create/edit surface. Owns the write path so call sites
 * never see `saveProfiles` or construct profile records themselves.
 */
export function useAgentProfileEditor(serverId: string | null): AgentProfileEditorControls {
  const { t } = useTranslation();
  const toast = useToast();
  const { profiles, mutateProfiles } = useAgentProfiles(serverId);
  const { entries } = useProvidersSnapshot(serverId, { cwd: null });
  const [request, setRequest] = useState<EditorRequest | null>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      toast.dismiss(PROFILE_SAVED_TOAST_ID);
    };
  }, [toast]);

  const undoCreate = useCallback(
    async (profileId: string): Promise<void> => {
      try {
        await mutateProfiles((current) => removeAgentProfileById(current, profileId));
      } catch (error) {
        toast.error(toErrorMessage(error));
      }
    },
    [mutateProfiles, toast],
  );

  const handleToastEdit = useCallback(
    (profile: AgentProfile) => {
      toast.dismiss(PROFILE_SAVED_TOAST_ID);
      setRequest({ mode: "edit", profile });
    },
    [toast],
  );

  const handleToastUndo = useCallback(
    (profileId: string) => {
      toast.dismiss(PROFILE_SAVED_TOAST_ID);
      void undoCreate(profileId);
    },
    [toast, undoCreate],
  );

  const quickCreateFromModel = useCallback(
    async (seed: AgentProfileSeed): Promise<AgentProfile | null> => {
      const value = buildInstantAgentProfile({ seed, entries });
      if (!value) {
        return null;
      }
      const created = createAgentProfileRecord(value);
      try {
        const written = await mutateProfiles((current) => [...current, created]);
        if (!written || !mountedRef.current) {
          return written ? created : null;
        }
        toast.show(
          <ProfileSavedToastContent
            profile={created}
            onEditProfile={handleToastEdit}
            onUndoProfile={handleToastUndo}
          />,
          PROFILE_SAVED_TOAST_OPTIONS,
        );
        return created;
      } catch (error) {
        toast.error(toErrorMessage(error));
        return null;
      }
    },
    [entries, handleToastEdit, handleToastUndo, mutateProfiles, toast],
  );

  const openCreateFromModel = useCallback((seed: AgentProfileSeed) => {
    setRequest({ mode: "create", seed });
  }, []);

  const openEdit = useCallback(
    (profileId: string) => {
      const profile = profiles?.find((entry) => entry.id === profileId);
      if (!profile) {
        return;
      }
      setRequest({ mode: "edit", profile });
    },
    [profiles],
  );

  const close = useCallback(() => setRequest(null), []);

  const handleSave = useCallback(
    async (value: AgentProfileValue) => {
      const savedRequest = request;
      const editing = savedRequest?.mode === "edit" ? savedRequest.profile : undefined;
      const written = await mutateProfiles((current) =>
        editing
          ? current.map((entry) => (entry.id === editing.id ? { id: entry.id, ...value } : entry))
          : [...current, { id: generateAgentProfileId(), ...value }],
      );
      if (!written) {
        return;
      }
      setRequest((current) => (current === savedRequest ? null : current));
    },
    [mutateProfiles, request],
  );

  const handleRemove = useCallback(
    (profileId: string) => {
      const profile = profiles?.find((entry) => entry.id === profileId);
      if (!profile) {
        return;
      }
      const confirmAndRemove = async () => {
        const confirmed = await confirmDialog({
          title: t("settings.host.agentProfiles.removeConfirmTitle"),
          message: t("settings.host.agentProfiles.removeConfirmMessage", { name: profile.name }),
          confirmLabel: t("settings.host.agentProfiles.remove"),
          cancelLabel: t("common.actions.cancel"),
          destructive: true,
        });
        if (!confirmed) {
          return;
        }
        try {
          const updated = await mutateProfiles((current) =>
            removeAgentProfileById(current, profileId),
          );
          if (updated) {
            setRequest((current) =>
              current?.mode === "edit" && current.profile.id === profileId ? null : current,
            );
          }
        } catch (error) {
          const detail = toErrorMessage(error);
          toast.error(
            detail
              ? `${t("common.errors.unableToSave")}: ${detail}`
              : t("common.errors.unableToSave"),
          );
        }
      };
      void confirmAndRemove();
    },
    [mutateProfiles, profiles, t, toast],
  );

  const element = useMemo(
    () => (
      <AgentProfileEditModal
        serverId={serverId ?? ""}
        visible={request !== null}
        mode={request?.mode ?? "create"}
        {...(request?.mode === "edit" && request.profile ? { profile: request.profile } : {})}
        {...(request?.mode === "create" && request.seed ? { seed: request.seed } : {})}
        onClose={close}
        onSave={handleSave}
        onRemove={handleRemove}
      />
    ),
    [close, handleRemove, handleSave, request, serverId],
  );

  return useMemo(
    () => ({ quickCreateFromModel, undoCreate, openCreateFromModel, openEdit, element }),
    [element, openCreateFromModel, openEdit, quickCreateFromModel, undoCreate],
  );
}
