// On a phone a tool call opens in a shadcn bottom Drawer instead of expanding inline.
import { createContext, useCallback, useContext, useMemo, useReducer, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { ToolCallDetail } from "@/protocol/agent-types";
import { ToolCallDetailsContent } from "@/tool-calls/tool-call-details";
import type { ToolCallIconComponent } from "@/tool-calls/tool-call-icon";
import { Drawer, DrawerClose, DrawerContent, DrawerHeader, DrawerTitle } from "@/ui/drawer";
import { Button } from "@/ui/button";
import { X } from "lucide-react";

export interface ToolCallSheetData {
  toolName: string;
  displayName: string;
  summary?: string;
  detail?: ToolCallDetail;
  errorText?: string;
  icon: ToolCallIconComponent;
  showLoadingSkeleton?: boolean;
}

interface ToolCallSheetContextValue {
  openToolCall: (data: ToolCallSheetData) => void;
  closeToolCall: () => void;
}

const ToolCallSheetContext = createContext<ToolCallSheetContextValue | null>(null);

export function useToolCallSheet(): ToolCallSheetContextValue {
  const context = useContext(ToolCallSheetContext);
  if (!context) throw new Error("useToolCallSheet must be used within a ToolCallSheetProvider");
  return context;
}

type Sheet = { revision: number | undefined; data: ToolCallSheetData; open: boolean } | null;
type SheetAction =
  | { type: "open"; revision: number | undefined; data: ToolCallSheetData }
  | { type: "close" }
  | { type: "closed" }
  | { type: "invalidate" };

function reduceSheet(sheet: Sheet, action: SheetAction): Sheet {
  switch (action.type) {
    case "open":
      return { revision: action.revision, data: action.data, open: true };
    case "close":
      return sheet ? { ...sheet, open: false } : null;
    case "closed":
      return sheet?.open ? sheet : null;
    case "invalidate":
      return null;
  }
}

export function ToolCallSheetProvider({
  children,
  accessRevision,
}: {
  children: ReactNode;
  accessRevision: number | undefined;
}) {
  const [sheet, dispatch] = useReducer(reduceSheet, null);
  // Discard protected details before commit without remounting the conversation viewport.
  if (sheet && sheet.revision !== accessRevision) dispatch({ type: "invalidate" });
  const contextValue = useMemo<ToolCallSheetContextValue>(
    () => ({
      openToolCall: (data) => dispatch({ type: "open", revision: accessRevision, data }),
      closeToolCall: () => dispatch({ type: "close" }),
    }),
    [accessRevision],
  );
  const handleOpenChange = useCallback((open: boolean) => {
    if (!open) dispatch({ type: "close" });
  }, []);
  const handleAnimationEnd = useCallback((open: boolean) => {
    if (!open) dispatch({ type: "closed" });
  }, []);
  return (
    <ToolCallSheetContext value={contextValue}>
      {children}
      <Drawer
        key={accessRevision}
        open={sheet?.open ?? false}
        onOpenChange={handleOpenChange}
        onAnimationEnd={handleAnimationEnd}
      >
        <DrawerContent aria-describedby={undefined}>
          {sheet ? <ToolCallSheetContent data={sheet.data} /> : null}
        </DrawerContent>
      </Drawer>
    </ToolCallSheetContext>
  );
}

function ToolCallSheetContent({ data }: { data: ToolCallSheetData }) {
  const { t } = useTranslation();
  const { toolName, displayName, detail, errorText, icon: Icon, showLoadingSkeleton } = data;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <DrawerHeader className="flex-row items-center gap-2">
        <Icon size={16} color="currentColor" />
        <DrawerTitle className="min-w-0 flex-1 truncate text-left">{displayName}</DrawerTitle>
        <DrawerClose asChild>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("common.actions.close")}
            data-testid="tool-call-sheet-close"
          >
            <X />
          </Button>
        </DrawerClose>
      </DrawerHeader>
      {/* The page colour: detail blocks are flat on their background. */}
      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
        <ToolCallDetailsContent
          toolName={toolName}
          detail={detail}
          errorText={errorText}
          fillAvailableHeight
          showLoadingSkeleton={showLoadingSkeleton}
        />
      </div>
    </div>
  );
}
