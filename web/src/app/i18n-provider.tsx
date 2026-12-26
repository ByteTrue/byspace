import { type ReactNode, useMemo } from "react";
import { I18nextProvider } from "react-i18next";
import { useAppSettings } from "@/hooks/use-settings";
import { i18n } from "@/i18n/i18next";
import { resolveSupportedLocale } from "@/i18n/locales";
import { ensureI18nLanguageForRender } from "@/i18n/sync-language";

interface I18nProviderProps {
  children: ReactNode;
}

function getSystemLocales(): string[] {
  return typeof navigator === "undefined" ? [] : [...navigator.languages];
}

export function I18nProvider({ children }: I18nProviderProps) {
  const { settings } = useAppSettings();
  const systemLocales = useMemo(() => getSystemLocales(), []);
  const locale = resolveSupportedLocale(settings.language, systemLocales);

  ensureI18nLanguageForRender(locale, i18n);

  return <I18nextProvider i18n={i18n}>{children}</I18nextProvider>;
}
