import { QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { HostRuntimeBootstrapProvider } from "@/app/_layout";
import { HostRefusalSheetHost } from "@/hosts/host-refusal-sheet";
import { HostConfirmationSheetHost } from "@/hosts/host-confirmation-sheet";
import { AppearanceProvider } from "@/appearance/provider";
import { SidebarCalloutProvider } from "@/sidebar/sidebar-callout-context";
import { ToastProvider } from "@/contexts/toast-context";
import { queryClient } from "@/data/query-client";
import { I18nProvider } from "@/app/i18n-provider";
import { KeyboardActionDispatcherProvider } from "@/keyboard/keyboard-action-dispatcher-context";
import { WebAppProvider } from "@/app/web-app";
import { AppChrome } from "@/app/app-chrome";
import { DownloadToast } from "@/app/download-toast";
import { AppDiagnosticHost } from "@/app/diagnostic-host";
import { ChangelogHost } from "@/changelog/changelog-host";
import { ProviderSettingsHost } from "@/app/provider-settings-host";
import { ConfirmDialogHost } from "@/app/confirm-dialog-host";
import { McpServerApprovalPrompts } from "@/mcp-server/approval-prompt";
import { KeyboardShortcutsDialog } from "@/app/keyboard-shortcuts-dialog";
import {
  AlertToastBridge,
  DraftFlushOnBackground,
  FaviconStatusSync,
  HostSessionManager,
  OfferLinkHost,
  PushNotificationRouter,
} from "@/app/global-listeners";
import { AddProjectFlowHost } from "@/app/add-project-flow-host";
import { RootErrorBoundary } from "@/app/root-error-boundary";
import { TooltipProvider } from "@/ui/tooltip";
import { WorkspaceArchiveUndoShortcutHost } from "@/workspace/archive-undo-shortcut";
import { HOVER_OPEN_DELAY_MS } from "@/widgets/hover-timing";

// The provider order follows archive/expo-app:packages/app/src/app/_layout.tsx (RootLayout > RootProviders >
// RuntimeProviders > ProvidersWrapper).

function RootProviders({ children }: { children: ReactNode }) {
  return (
    <QueryClientProvider client={queryClient}>
      <I18nProvider>
        <RootErrorBoundary>
          <KeyboardActionDispatcherProvider>
            <ToastProvider>
              <AlertToastBridge />
              <WorkspaceArchiveUndoShortcutHost />
              <WebAppProvider>{children}</WebAppProvider>
            </ToastProvider>
          </KeyboardActionDispatcherProvider>
        </RootErrorBoundary>
      </I18nProvider>
    </QueryClientProvider>
  );
}

function RuntimeProviders({ children }: { children: ReactNode }) {
  return (
    <HostRuntimeBootstrapProvider>
      <PushNotificationRouter />
      <SidebarCalloutProvider>
        <AppearanceProvider>
          <OfferLinkHost />
          <HostSessionManager />
          <FaviconStatusSync />
          <DraftFlushOnBackground />
          {children}
        </AppearanceProvider>
      </SidebarCalloutProvider>
    </HostRuntimeBootstrapProvider>
  );
}

export function Root() {
  return (
    <RootProviders>
      <RuntimeProviders>
        <TooltipProvider delayDuration={HOVER_OPEN_DELAY_MS} skipDelayDuration={0}>
          <AppChrome />
          <HostRefusalSheetHost />
          <HostConfirmationSheetHost />
          <McpServerApprovalPrompts />
          <DownloadToast />
          <ConfirmDialogHost />
          <KeyboardShortcutsDialog />
          <AddProjectFlowHost />
          <ProviderSettingsHost />
          <ChangelogHost />
          <AppDiagnosticHost />
        </TooltipProvider>
      </RuntimeProviders>
    </RootProviders>
  );
}
