import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { writeText } from "@/platform/clipboard";

type CopyStatus = "idle" | "pending" | "copied" | "failed";

export function useCopyFeedback(value: string | null) {
  const { t } = useTranslation();
  const [status, setStatus] = useState<CopyStatus>("idle");
  const generation = useRef(0);

  // Invalidate late completions without storing the copied text in the feedback.
  useLayoutEffect(() => {
    generation.current++;
    setStatus("idle");
  }, [value]);

  useEffect(() => {
    if (status !== "copied") return;
    const timer = window.setTimeout(() => setStatus("idle"), 2000);
    return () => window.clearTimeout(timer);
  }, [status]);

  const copy = useCallback(async () => {
    if (!value || status === "pending") return;
    const attempt = generation.current;
    setStatus("pending");
    const copied = await writeText(value).catch(() => false);
    if (generation.current === attempt) setStatus(copied ? "copied" : "failed");
  }, [status, value]);

  let label = t("common.actions.copy");
  if (status === "pending") label = `${label}...`;
  if (status === "copied") label = t("common.states.copied");
  if (status === "failed") label = t("common.actions.retry");
  return {
    copy,
    pending: status === "pending",
    error: status === "failed" ? t("common.errors.unableToCopy") : undefined,
    label,
  };
}
