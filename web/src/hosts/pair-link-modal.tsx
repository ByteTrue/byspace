// Port of archive/expo-app:packages/app/src/hosts/pair-link-modal.tsx: the paste-a-pairing-link form; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/add-host-modals.py; edit it directly.
import { useCallback, useMemo, useRef, useState, type ChangeEvent } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "lucide-react";
import type { HostProfile } from "@/types/host-connection";
import { useHosts, useHostMutations } from "@/runtime/host-runtime";
import { pairWithOfferUrl, parsePairingOfferUrl } from "@/utils/pair-offer";
import { getConnectionHelloRejection } from "@/utils/test-daemon-connection";
import { resolveHostRefusal, type HostRefusalPresentation } from "@/hosts/host-refusal";
import { HostRefusalInlineAlert } from "@/hosts/host-refusal-body";
import { useOfferConfirmation } from "@/hosts/use-offer-confirmation";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Button } from "@/ui/button";
import { useThemeObject } from "@/app/theme-object";
import { Input } from "@/ui/input";

export interface PairLinkModalProps {
  visible: boolean;
  // Prefills the link field, e.g. for a `#offer=` deep link or QR scan that just arrived.
  initialOfferUrl?: string;
  onClose: () => void;
  onCancel?: () => void;
  onSaved?: (result: {
    profile: HostProfile;
    serverId: string;
    hostname: string | null;
    isNewHost: boolean;
  }) => void;
}

export function PairLinkModal({
  visible,
  initialOfferUrl,
  onClose,
  onCancel,
  onSaved,
}: PairLinkModalProps) {
  const theme = useThemeObject();
  const { t } = useTranslation();
  const daemons = useHosts();
  const { upsertConnectionFromOfferUrl: upsertDaemonFromOfferUrl } = useHostMutations();
  const { confirmOffer, resetOfferConfirmation } = useOfferConfirmation();

  const offerUrlRef = useRef(initialOfferUrl ?? "");
  const inputRef = useRef<HTMLInputElement>(null);
  // The pairing link never carries the daemon password; a relay connection proves it out of band.
  const [daemonPassword, setDaemonPassword] = useState("");
  const [isSaving, setIsSaving] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  const [refusalPresentation, setRefusalPresentation] = useState<HostRefusalPresentation | null>(
    null,
  );

  const clearInput = useCallback(() => {
    offerUrlRef.current = "";
    if (inputRef.current) inputRef.current.value = "";
    setRefusalPresentation(null);
  }, []);

  const pairIcon = useMemo(
    () => <Link size={16} color={theme.colors.accentForeground} />,
    [theme.colors.accentForeground],
  );

  const handleClose = useCallback(() => {
    if (isSaving) return;
    clearInput();
    setErrorMessage("");
    setRefusalPresentation(null);
    resetOfferConfirmation();
    onClose();
  }, [isSaving, clearInput, onClose, resetOfferConfirmation]);

  const handleCancel = useCallback(() => {
    if (isSaving) return;
    clearInput();
    setErrorMessage("");
    setRefusalPresentation(null);
    (onCancel ?? onClose)();
  }, [isSaving, clearInput, onCancel, onClose]);

  const handleSave = useCallback(async () => {
    if (isSaving) return;
    const raw = offerUrlRef.current.trim();
    const parsed = parsePairingOfferUrl(raw);
    if (!parsed.ok) {
      const message = t(`pairing.link.errors.${parsed.errorKey}`);
      setErrorMessage(message);
      return;
    }

    try {
      setIsSaving(true);
      setErrorMessage("");
      setRefusalPresentation(null);

      const password = daemonPassword.trim();
      const offer = parsed.offer;
      if (!(await confirmOffer(offer))) return;
      const { profile, hostname, isNewHost } = await pairWithOfferUrl({
        rawUrl: raw,
        offer,
        knownServerIds: daemons.map((daemon) => daemon.serverId),
        existingHosts: daemons,
        upsert: upsertDaemonFromOfferUrl,
        ...(password ? { daemonPassword: password } : {}),
      });
      onSaved?.({ profile, serverId: parsed.offer.serverId, hostname, isNewHost });
      handleClose();
    } catch (error) {
      const rejection = getConnectionHelloRejection(error);
      if (rejection) {
        const saved = daemons.find((daemon) => daemon.serverId === parsed.offer.serverId);
        setRefusalPresentation(
          resolveHostRefusal({
            rejection,
            hostName: saved?.label.trim() || parsed.offer.serverId,
            t,
            canUpdateApp: true,
            canScanQr: false,
          }),
        );
        return;
      }
      const message =
        error instanceof Error ? error.message : t("pairing.link.errors.unableToPair");
      setErrorMessage(message);
    } finally {
      setIsSaving(false);
    }
  }, [
    confirmOffer,
    daemonPassword,
    daemons,
    handleClose,
    isSaving,
    onSaved,
    t,
    upsertDaemonFromOfferUrl,
  ]);

  const handleChangeDaemonPassword = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    setDaemonPassword(event.target.value);
    setErrorMessage("");
  }, []);
  const handleChangeOfferUrl = useCallback((next: string) => {
    offerUrlRef.current = next;
    setErrorMessage("");
    setRefusalPresentation(null);
  }, []);
  const handleChangeOfferUrlInput = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => handleChangeOfferUrl(event.target.value),
    [handleChangeOfferUrl],
  );

  const handleSavePress = useCallback(() => {
    void handleSave();
  }, [handleSave]);

  const header = useMemo<SheetHeader>(() => ({ title: t("pairing.link.title") }), [t]);

  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={handleClose}
      testID="pair-link-modal"
    >
      <span className="text-sm leading-[normal] text-muted-foreground">
        {t("pairing.link.helper")}
      </span>

      <div className="flex flex-col gap-2">
        <span className="text-sm leading-[normal] font-medium text-muted-foreground">
          {t("pairing.link.label")}
        </span>
        <Input
          ref={inputRef}
          defaultValue={initialOfferUrl}
          data-testid="pair-link-input"
          aria-label={t("pairing.link.label")}
          onChange={handleChangeOfferUrlInput}
          placeholder="https://app.byspace.cc.cd/#offer=..."
          autoFocus={!initialOfferUrl}
          autoCapitalize="none"
          autoCorrect="off"
          inputMode="url"
        />
        <span className="text-sm leading-[normal] font-medium text-muted-foreground">
          {t("pairing.setupGuide.fields.daemonPassword")}
        </span>
        <Input
          type="password"
          data-testid="pair-link-daemon-password-input"
          aria-label={t("pairing.setupGuide.fields.daemonPassword")}
          onChange={handleChangeDaemonPassword}
          placeholder={t("pairing.setupGuide.fields.daemonPasswordPlaceholder")}
          autoFocus={Boolean(initialOfferUrl)}
          autoCapitalize="none"
          autoCorrect="off"
        />
        <span className="text-sm leading-[normal] text-muted-foreground">
          {t("pairing.setupGuide.fields.daemonPasswordHelper")}
        </span>
        {refusalPresentation ? (
          <HostRefusalInlineAlert presentation={refusalPresentation} testID="pair-link-refusal" />
        ) : null}
        {errorMessage ? (
          <span className="whitespace-pre-line text-sm leading-[normal] text-destructive">
            {errorMessage}
          </span>
        ) : null}
      </div>

      <div className="mt-2 flex flex-row gap-3">
        <Button
          className="flex-1"
          variant="secondary"
          onClick={handleCancel}
          data-testid="pair-link-cancel"
          aria-label={t("pairing.link.actions.cancel")}
          disabled={isSaving}
        >
          {t("pairing.link.actions.cancel")}
        </Button>
        <Button
          className="flex-1"
          variant="default"
          onClick={handleSavePress}
          data-testid="pair-link-submit"
          aria-label={t("pairing.link.actions.pair")}
          disabled={isSaving}
        >
          {pairIcon}
          {isSaving ? t("pairing.link.actions.pairing") : t("pairing.link.actions.pair")}
        </Button>
      </div>
    </AdaptiveModalSheet>
  );
}
