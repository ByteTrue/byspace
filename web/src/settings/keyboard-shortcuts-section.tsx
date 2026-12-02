import { MoreHorizontal, Pencil, Undo2, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import { useKeyboardShortcutOverrides } from "@/hooks/use-keyboard-shortcut-overrides";
import { useHardwareKeyboardPresent } from "@/keyboard/availability";
import {
  buildKeyboardShortcutHelpSections,
  getBindingIdForAction,
  getDefaultKeysForAction,
  isShortcutCaptureComplete,
  normalizeCapturedShortcutCombo,
  resolveShortcutKeysForAction,
  type KeyboardShortcutHelpRow,
} from "@/keyboard/keyboard-shortcuts";
import {
  comboStringToShortcutKeys,
  heldModifiersFromEvent,
  keyboardEventToComboString,
} from "@/keyboard/shortcut-string";
import { useKeyboardShortcutsStore } from "@/keyboard/shortcuts-store";
import { Button } from "@/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import type { ShortcutKey } from "@/utils/format-shortcut";
import { getShortcutOs } from "@/utils/shortcut-platform";
import { Shortcut } from "@/widgets/shortcut";

const EMPTY_CAPTURED_COMBOS: string[] = [];

function ShortcutSequence({
  chord,
  heldModifiers,
}: {
  chord: string[] | null;
  heldModifiers: string | null;
}) {
  const { t } = useTranslation();
  const displayChord = useMemo(() => {
    const combos = [...(chord ?? [])];
    if (heldModifiers) {
      combos.push(heldModifiers);
    }
    return combos.map(comboStringToShortcutKeys);
  }, [chord, heldModifiers]);

  if ((!chord || chord.length === 0) && !heldModifiers) {
    return (
      <span className="text-sm text-muted-foreground">{t("settings.shortcuts.capturePrompt")}</span>
    );
  }

  return <Shortcut chord={displayChord} />;
}

function ShortcutRowKeys({
  displayChord,
  isCapturing,
  capturedCombos,
  heldModifiers,
}: {
  displayChord: ShortcutKey[][] | null;
  isCapturing: boolean;
  capturedCombos: string[];
  heldModifiers: string | null;
}) {
  const { t } = useTranslation();

  if (isCapturing) {
    return <ShortcutSequence chord={capturedCombos} heldModifiers={heldModifiers} />;
  }
  if (displayChord === null) {
    return (
      <span className="text-sm text-muted-foreground">{t("settings.shortcuts.unassigned")}</span>
    );
  }
  return <Shortcut chord={displayChord} />;
}

function ShortcutActionsMenu({
  row,
  bindLabel,
  showClear,
  showReset,
  onRebind,
  onClear,
  onReset,
}: {
  row: KeyboardShortcutHelpRow;
  bindLabel: "bind" | "rebind";
  showClear: boolean;
  showReset: boolean;
  onRebind: () => void;
  onClear: () => void;
  onReset: () => void;
}) {
  const { t } = useTranslation();

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={t("settings.shortcuts.actions.menu", { name: t(row.labelKey) })}
          data-testid={`shortcut-actions-${row.id}`}
        >
          <MoreHorizontal className="size-3.5 text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-[220px]">
        <DropdownMenuItem onSelect={onRebind} data-testid={`shortcut-bind-${row.id}`}>
          <Pencil className="size-3.5 text-muted-foreground" />
          <span>{t(`settings.shortcuts.actions.${bindLabel}`)}</span>
        </DropdownMenuItem>
        {showClear ? (
          <DropdownMenuItem onSelect={onClear} data-testid={`shortcut-clear-${row.id}`}>
            <X className="size-3.5 text-muted-foreground" />
            <span>{t("settings.shortcuts.actions.clear")}</span>
          </DropdownMenuItem>
        ) : null}
        {showReset ? (
          <DropdownMenuItem onSelect={onReset} data-testid={`shortcut-reset-${row.id}`}>
            <Undo2 className="size-3.5 text-muted-foreground" />
            <span>{t("settings.shortcuts.actions.reset")}</span>
          </DropdownMenuItem>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function ShortcutRow({
  row,
  bindingId,
  displayChord,
  hasOverride,
  hasDefault,
  isCapturing,
  capturedCombos,
  heldModifiers,
  onStartCapture,
  onSaveCapture,
  onCancelCapture,
  onClearOverride,
  onRemoveOverride,
}: {
  row: KeyboardShortcutHelpRow;
  bindingId: string | null;
  displayChord: ShortcutKey[][] | null;
  hasOverride: boolean;
  hasDefault: boolean;
  isCapturing: boolean;
  capturedCombos: string[];
  heldModifiers: string | null;
  onStartCapture: (bindingId: string) => void;
  onSaveCapture: () => void;
  onCancelCapture: () => void;
  onClearOverride: (bindingId: string) => void;
  onRemoveOverride: (bindingId: string) => void;
}) {
  const { t } = useTranslation();
  const isBindable = bindingId !== null;
  const showDone = isCapturing && capturedCombos.length > 0;
  const captureComplete =
    bindingId !== null && isShortcutCaptureComplete(bindingId, capturedCombos);
  const showClear = displayChord !== null;
  const showReset = hasOverride && hasDefault;
  const bindLabel = displayChord === null ? "bind" : "rebind";

  const handleRebind = useCallback(() => {
    if (bindingId) onStartCapture(bindingId);
  }, [bindingId, onStartCapture]);

  const handleClear = useCallback(() => {
    if (bindingId) onClearOverride(bindingId);
  }, [bindingId, onClearOverride]);

  const handleReset = useCallback(() => {
    if (bindingId) onRemoveOverride(bindingId);
  }, [bindingId, onRemoveOverride]);

  return (
    <SettingsRow label={t(row.labelKey)}>
      <div className="flex items-center gap-2">
        <div className="flex flex-col items-end">
          <ShortcutRowKeys
            displayChord={displayChord}
            isCapturing={isCapturing}
            capturedCombos={capturedCombos}
            heldModifiers={heldModifiers}
          />
          {showDone && !captureComplete ? (
            <span className="text-xs text-muted-foreground">
              {t("settings.shortcuts.captureIndexPrompt")}
            </span>
          ) : null}
        </div>
        {isCapturing ? (
          <>
            {showDone ? (
              <Button variant="ghost" size="sm" disabled={!captureComplete} onClick={onSaveCapture}>
                {t("settings.shortcuts.actions.done")}
              </Button>
            ) : null}
            {isBindable ? (
              <Button variant="ghost" size="sm" onClick={onCancelCapture}>
                {t("settings.shortcuts.actions.cancel")}
              </Button>
            ) : null}
          </>
        ) : (
          <div className="flex size-8 items-center justify-center">
            {isBindable ? (
              <ShortcutActionsMenu
                row={row}
                bindLabel={bindLabel}
                showClear={showClear}
                showReset={showReset}
                onRebind={handleRebind}
                onClear={handleClear}
                onReset={handleReset}
              />
            ) : null}
          </div>
        )}
      </div>
    </SettingsRow>
  );
}

export function KeyboardShortcutsSection() {
  const { t } = useTranslation();
  const hardwareKeyboardPresent = useHardwareKeyboardPresent();
  const [capturingBindingId, setCapturingBindingId] = useState<string | null>(null);
  const [capturedCombos, setCapturedCombos] = useState<string[]>([]);
  const [heldModifiers, setHeldModifiers] = useState<string | null>(null);
  const { overrides, hasOverrides, setOverride, clearOverride, removeOverride, resetAll } =
    useKeyboardShortcutOverrides();
  const setCapturingShortcut = useKeyboardShortcutsStore((s) => s.setCapturingShortcut);

  const isMac = getShortcutOs() === "mac";
  const sections = buildKeyboardShortcutHelpSections({ isMac });

  const cancelCapture = useCallback(() => {
    setCapturedCombos([]);
    setHeldModifiers(null);
    setCapturingBindingId(null);
    setCapturingShortcut(false);
  }, [setCapturingShortcut]);

  const startCapture = useCallback(
    (bindingId: string) => {
      setCapturedCombos([]);
      setHeldModifiers(null);
      setCapturingBindingId(bindingId);
      setCapturingShortcut(true);
    },
    [setCapturingShortcut],
  );

  const saveCapture = useCallback(() => {
    if (
      capturingBindingId === null ||
      !isShortcutCaptureComplete(capturingBindingId, capturedCombos)
    ) {
      return;
    }
    void setOverride(capturingBindingId, capturedCombos.join(" "));
    cancelCapture();
  }, [capturingBindingId, capturedCombos, setOverride, cancelCapture]);

  useEffect(() => {
    if (capturingBindingId === null) return;
    function handleKeyDown(event: KeyboardEvent) {
      if (capturingBindingId === null) return;
      event.preventDefault();
      event.stopPropagation();
      if (event.code === "Backspace" && heldModifiersFromEvent(event) === null) {
        setCapturedCombos((current) => current.slice(0, -1));
        return;
      }
      const comboString = keyboardEventToComboString(event);
      if (comboString === null) {
        setHeldModifiers(heldModifiersFromEvent(event));
        return;
      }
      setHeldModifiers(null);
      const capturedCombo = normalizeCapturedShortcutCombo(capturingBindingId, comboString);
      setCapturedCombos((current) => [...current, capturedCombo]);
    }
    window.addEventListener("keydown", handleKeyDown, true);
    return () => {
      window.removeEventListener("keydown", handleKeyDown, true);
    };
  }, [capturingBindingId]);

  useEffect(() => {
    return () => {
      setCapturingShortcut(false);
    };
  }, [setCapturingShortcut]);

  const handleResetAll = useCallback(() => void resetAll(), [resetAll]);
  const handleClearOverride = useCallback(
    (bindingId: string) => void clearOverride(bindingId),
    [clearOverride],
  );
  const handleRemoveOverride = useCallback(
    (bindingId: string) => void removeOverride(bindingId),
    [removeOverride],
  );

  if (!hardwareKeyboardPresent) return null;

  const resetAllButton = hasOverrides ? (
    <Button variant="ghost" size="sm" onClick={handleResetAll}>
      {t("settings.shortcuts.actions.resetAll")}
    </Button>
  ) : undefined;

  return (
    <div className="flex flex-col gap-6">
      {sections.map(function (section, sectionIndex) {
        return (
          <SettingsSection
            key={section.id}
            title={t(section.titleKey)}
            trailing={sectionIndex === 0 ? resetAllButton : undefined}
          >
            <SettingsCard>
              {section.rows.map(function (row) {
                const platform = { isMac };
                const bindingId = getBindingIdForAction(row.id, platform);
                const displayChord = resolveShortcutKeysForAction(row.id, overrides, platform);
                const hasOverride = bindingId !== null && bindingId in overrides;
                const hasDefault = getDefaultKeysForAction(row.id, platform) !== null;

                return (
                  <ShortcutRow
                    key={row.id}
                    row={row}
                    bindingId={bindingId}
                    displayChord={displayChord}
                    hasOverride={hasOverride}
                    hasDefault={hasDefault}
                    isCapturing={capturingBindingId === bindingId}
                    capturedCombos={
                      capturingBindingId === bindingId ? capturedCombos : EMPTY_CAPTURED_COMBOS
                    }
                    heldModifiers={capturingBindingId === bindingId ? heldModifiers : null}
                    onStartCapture={startCapture}
                    onSaveCapture={saveCapture}
                    onCancelCapture={cancelCapture}
                    onClearOverride={handleClearOverride}
                    onRemoveOverride={handleRemoveOverride}
                  />
                );
              })}
            </SettingsCard>
          </SettingsSection>
        );
      })}
    </div>
  );
}
