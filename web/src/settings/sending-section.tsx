import { useCallback, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";
import { SettingsSection } from "@/components/settings";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useAppSettings } from "@/hooks/use-settings";
import { useHardwareKeyboardPresent } from "@/lib/keyboard-availability";
import { getShortcutOs } from "@/lib/shortcut-platform";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";

const SEND_SHORTCUTS = ["enter", "mod-enter"] as const;
const SEND_BEHAVIORS = ["interrupt", "steer", "queue"] as const;
const SEND_TRIGGER = "gap-2 rounded-full px-4 dark:bg-transparent [&_svg]:size-3";

export function SendingSection() {
  const { t } = useTranslation();
  const { settings, updateSettings } = useAppSettings();
  const hardwareKeyboardPresent = useHardwareKeyboardPresent();
  const isCompact = useIsCompactFormFactor();
  const triggerClass = cn(SEND_TRIGGER, isCompact && "px-6 data-[size=default]:h-11");
  const optionClass = isCompact ? "min-h-11" : undefined;
  const modifier = getShortcutOs() === "mac" ? "⌘" : "Ctrl";
  const sendTrigger = useRef<HTMLButtonElement>(null);
  const sendHint = useRef<HTMLParagraphElement>(null);
  const [menuPosition, setMenuPosition] = useState({
    collisionPadding: { top: 0, bottom: 8 },
    sideOffset: 4,
  });
  let descriptions = "descriptions";
  if (!hardwareKeyboardPresent) descriptions = "touchDescriptions";
  else if (settings.sendShortcut === "mod-enter") descriptions = "commandEnterDescriptions";
  const shortcutLabel = (value: (typeof SEND_SHORTCUTS)[number]) =>
    t(`settings.general.sendShortcut.options.${value}`, { modifier });
  const behaviorLabel = (value: (typeof SEND_BEHAVIORS)[number]) =>
    t(`settings.general.defaultSend.options.${value}`);
  const sendShortcutTitle = t("settings.general.sendShortcut.label");
  const defaultSendTitle = t("settings.general.defaultSend.label");

  const handleSendMenuOpenChange = useCallback((open: boolean) => {
    const trigger = sendTrigger.current;
    if (!open || !trigger) return;
    // Keep the consequence visible when a short viewport would flip the menu over it.
    if (trigger.getBoundingClientRect().bottom > window.innerHeight / 2) {
      sendHint.current?.scrollIntoView({ block: "start" });
    }
    const anchor = trigger.getBoundingClientRect();
    const hintBottom = sendHint.current?.getBoundingClientRect().bottom ?? anchor.top;
    setMenuPosition({
      collisionPadding: { top: Math.max(anchor.top, hintBottom), bottom: 8 },
      sideOffset: Math.max(4, hintBottom - anchor.bottom + 8),
    });
  }, []);
  const setSendShortcut = useCallback(
    (value: string) => {
      const sendShortcut = SEND_SHORTCUTS.find((option) => option === value);
      if (sendShortcut) void updateSettings({ sendShortcut });
    },
    [updateSettings],
  );
  const setSendBehavior = useCallback(
    (value: string) => {
      const sendBehavior = SEND_BEHAVIORS.find((option) => option === value);
      if (sendBehavior) void updateSettings({ sendBehavior });
    },
    [updateSettings],
  );

  return (
    <SettingsSection title={t("settings.general.sending")}>
      <ItemGroup className="gap-0 overflow-hidden rounded-lg border bg-card">
        {hardwareKeyboardPresent ? (
          <Item className="flex-nowrap rounded-none border-0 p-4">
            <ItemContent>
              <ItemTitle className="font-normal">{sendShortcutTitle}</ItemTitle>
            </ItemContent>
            <Select value={settings.sendShortcut} onValueChange={setSendShortcut}>
              <SelectTrigger
                aria-label={`${sendShortcutTitle}: ${shortcutLabel(settings.sendShortcut)}`}
                className={triggerClass}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent position="popper" align="end" className="min-w-[220px]">
                {SEND_SHORTCUTS.map((value) => (
                  <SelectItem key={value} value={value} className={optionClass}>
                    {shortcutLabel(value)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Item>
        ) : null}
        <Item
          className={cn(
            "items-center rounded-none border-0 p-4",
            hardwareKeyboardPresent && "border-t border-border",
          )}
        >
          <ItemContent className="min-w-36">
            <ItemTitle className="font-normal">{defaultSendTitle}</ItemTitle>
            <ItemDescription ref={sendHint} className="line-clamp-none text-xs leading-normal">
              {t(`settings.general.defaultSend.${descriptions}.${settings.sendBehavior}`, {
                modifier,
              })}
            </ItemDescription>
          </ItemContent>
          <Select
            value={settings.sendBehavior}
            onValueChange={setSendBehavior}
            onOpenChange={handleSendMenuOpenChange}
          >
            <SelectTrigger
              ref={sendTrigger}
              aria-label={`${defaultSendTitle}: ${behaviorLabel(settings.sendBehavior)}`}
              className={cn("ml-auto", triggerClass)}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent
              position="popper"
              align="end"
              className="min-w-[220px]"
              collisionPadding={menuPosition.collisionPadding}
              sideOffset={menuPosition.sideOffset}
            >
              {SEND_BEHAVIORS.map((value) => (
                <SelectItem key={value} value={value} className={optionClass}>
                  {behaviorLabel(value)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Item>
      </ItemGroup>
    </SettingsSection>
  );
}
