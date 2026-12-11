import { writeText } from "@/platform/clipboard";
import { Copy, RotateCw } from "lucide-react";
import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
  AdaptiveModalSheet,
  SheetHeaderIconButton,
  type SheetHeader,
} from "@/widgets/adaptive-modal-sheet";
import { Spinner } from "@/ui/spinner";
import { Card, CardContent } from "@/ui/card";
import { CodeBlock, CodeBlockContent } from "@/ui/code-block";
import { useToast } from "@/contexts/toast-context";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";

/** The provider's diagnostic report, run on open, with copy and run again. */
export function DiagnosticSheet({
  serverId,
  provider,
  visible,
  onClose,
}: {
  serverId: string;
  provider: string;
  visible: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const toast = useToast();
  const connection = useHostRuntimeConnection(serverId);
  const [diagnostic, setDiagnostic] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  const fetchDiagnostic = useCallback(async () => {
    if (!connection) return;
    setLoading(true);
    try {
      const result = await connection.getProviderDiagnostic(provider);
      setDiagnostic(result.diagnostic);
    } catch (err) {
      setDiagnostic(
        err instanceof Error ? err.message : t("settings.providers.diagnostic.failedToFetch"),
      );
    } finally {
      setLoading(false);
    }
  }, [connection, provider, t]);

  useEffect(() => {
    if (visible) {
      void fetchDiagnostic();
    } else {
      setDiagnostic(null);
    }
  }, [visible, fetchDiagnostic]);

  const handleRefresh = useCallback(() => {
    if (loading) return;
    void fetchDiagnostic();
  }, [fetchDiagnostic, loading]);

  const handleCopy = useCallback(() => {
    if (!diagnostic) return;
    void writeText(diagnostic)
      .then(() => toast.copied(t("settings.providers.diagnostic.copyLabel")))
      .catch(() => toast.error(t("settings.providers.diagnostic.copyFailed")));
  }, [diagnostic, t, toast]);

  const header = useMemo<SheetHeader>(
    () => ({
      title: t("settings.providers.diagnostic.title"),
      actions: (
        <>
          <SheetHeaderIconButton
            label={t("settings.providers.diagnostic.copyAccessibility")}
            onPress={handleCopy}
            disabled={!diagnostic}
          >
            <Copy className="size-4" />
          </SheetHeaderIconButton>
          <SheetHeaderIconButton
            label={
              loading
                ? t("settings.providers.diagnostic.refreshingAccessibility")
                : t("settings.providers.diagnostic.refreshAccessibility")
            }
            onPress={handleRefresh}
            disabled={loading}
          >
            {loading ? <Spinner className="size-4" /> : <RotateCw className="size-4" />}
          </SheetHeaderIconButton>
        </>
      ),
    }),
    [diagnostic, handleCopy, handleRefresh, loading, t],
  );

  let body: ReactNode;
  if (loading && !diagnostic) {
    body = (
      <Card>
        <CardContent className="flex flex-row items-center gap-2 py-4">
          <Spinner className="size-4 text-muted-foreground" />
          <span className="text-sm text-muted-foreground">
            {t("settings.providers.diagnostic.running")}
          </span>
        </CardContent>
      </Card>
    );
  } else if (diagnostic) {
    body = (
      <CodeBlock className="max-h-[480px] overflow-auto">
        <CodeBlockContent className="whitespace-pre-wrap">{diagnostic}</CodeBlockContent>
      </CodeBlock>
    );
  } else {
    body = (
      <Card>
        <CardContent className="flex flex-row items-center gap-2 py-4">
          <span className="text-sm text-muted-foreground">
            {t("settings.providers.diagnostic.none")}
          </span>
        </CardContent>
      </Card>
    );
  }

  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={onClose}
      scrollable={false}
      testID="provider-diagnostic-sheet"
    >
      {body}
    </AdaptiveModalSheet>
  );
}
