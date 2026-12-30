// shadcn's responsive dialog: a Dialog on desktop and a bottom Drawer on a phone, with one header
// (back, leading icon, title, subtitle, actions, search), body and footer.
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  type ChangeEvent,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactElement,
  type ReactNode,
  type RefObject,
} from "react";
import { ArrowLeft, Search } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useIsCompactFormFactor } from "@/constants/layout";
import { cn } from "cn";
import { Button } from "@/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/ui/dialog";
import {
  Drawer,
  DrawerContent,
  DrawerDescription,
  DrawerFooter,
  DrawerHeader,
  DrawerTitle,
} from "@/ui/drawer";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/ui/input-group";

export type SheetKeyboard =
  | "interactive"
  | "none"
  | {
      keys?: readonly string[];
      onKeyDown?: (event: KeyboardEvent) => boolean | void;
    };

export interface SheetHeaderSearch {
  value?: string;
  onChange: (value: string) => void;
  onFocus?: () => void;
  onBlur?: () => void;
  resetKey?: string | number;
  placeholder?: string;
  autoFocus?: boolean;
  inputRef?: RefObject<HTMLInputElement | null>;
  testID?: string;
}

export interface SheetHeaderBack {
  onPress: () => void;
  label?: string;
  accessibilityLabel?: string;
}

export interface SheetHeader {
  title: string;
  titleTestID?: string;
  subtitle?: ReactNode;
  back?: SheetHeaderBack;
  leading?: ReactNode;
  actions?: ReactNode;
  search?: SheetHeaderSearch;
}

/** An icon button in the sheet header actions slot. */
export function SheetHeaderIconButton({
  label,
  onPress,
  disabled = false,
  testID,
  children,
}: {
  label: string;
  onPress: () => void;
  disabled?: boolean;
  testID?: string;
  children: ReactNode;
}): ReactElement {
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      onClick={onPress}
      disabled={disabled}
      aria-label={label}
      data-testid={testID}
    >
      {children}
    </Button>
  );
}

// The dialog's close animation (shadcn's data-closed duration).
const EXIT_DURATION_MS = 200;

/** A header search field: shadcn's input group with the search icon. */
export function SheetSearchField({ search }: { search: SheetHeaderSearch }) {
  const { t } = useTranslation();
  const { onChange } = search;
  const handleChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onChange(event.target.value),
    [onChange],
  );
  const placeholder = search.placeholder ?? t("common.actions.search");
  return (
    <InputGroup data-sheet-search="">
      <InputGroupAddon>
        <Search />
      </InputGroupAddon>
      <InputGroupInput
        ref={search.inputRef}
        key={search.resetKey}
        {...(search.value !== undefined ? { value: search.value } : {})}
        placeholder={placeholder}
        aria-label={placeholder}
        onChange={handleChange}
        onFocus={search.onFocus}
        onBlur={search.onBlur}
        autoCapitalize="none"
        autoCorrect="off"
        autoFocus={search.autoFocus}
        data-testid={search.testID}
      />
    </InputGroup>
  );
}

function SheetHeaderRow({
  header,
  Title,
  Description,
}: {
  header: SheetHeader;
  Title: typeof DialogTitle | typeof DrawerTitle;
  Description: typeof DialogDescription | typeof DrawerDescription;
}) {
  const { t } = useTranslation();
  const back = header.back;
  let subtitleNode: ReactNode = null;
  if (header.subtitle) {
    subtitleNode =
      typeof header.subtitle === "string" ? (
        <Description>{header.subtitle}</Description>
      ) : (
        <Description asChild>{header.subtitle}</Description>
      );
  }
  return (
    <div className="flex items-center gap-2">
      {back ? (
        <Button
          variant="ghost"
          size="icon-sm"
          onClick={back.onPress}
          aria-label={back.accessibilityLabel ?? back.label ?? t("common.actions.back")}
          data-testid="sheet-header-back"
        >
          <ArrowLeft />
        </Button>
      ) : null}
      {header.leading}
      <div className="flex min-w-0 flex-1 flex-col gap-1 text-left">
        <Title className="truncate" data-testid={header.titleTestID}>
          {header.title}
        </Title>
        {subtitleNode}
      </div>
      {header.actions ? <div className="flex items-center gap-2">{header.actions}</div> : null}
    </div>
  );
}

export interface AdaptiveModalSheetProps {
  header?: SheetHeader;
  headerClassName?: string;
  title?: string;
  visible: boolean;
  onClose: () => void;
  /** After the close animation has finished. */
  onDismiss?: () => void;
  children: ReactNode;
  /** Sticky footer rendered below the scrollable content. */
  footer?: ReactNode;
  footerClassName?: string;
  testID?: string;
  closeTestID?: string;
  /** Override the max width of the desktop dialog. */
  desktopMaxWidth?: number;
  /** Bound an author-owned list without changing content-sized dialogs. */
  desktopHeight?: number | string;
  /** Use a tall initial drawer for forms that need more room on compact screens. */
  tallOnCompact?: boolean;
  /** Focus the first interactive control when opening a compact drawer. */
  autoFocusOnCompact?: boolean;
  /** Override the captured opener when a preceding sheet has unmounted. */
  returnFocusRef?: RefObject<HTMLElement | null>;
  /** Snap points on mobile drawers (accepted for cross-platform parity). */
  snapPoints?: readonly string[];
  /** Whether clicking outside or pressing Escape dismisses the sheet. */
  dismissable?: boolean;
  /** Keyboard handling mode on mobile sheets. */
  keyboard?: SheetKeyboard;
  /** Whether the dialog supplies the scroll container. */
  scrollable?: boolean;
  /** Full body viewport below the header, including space beyond the content. */
  bodyClassName?: string;
  /** Layout for the body. */
  contentClassName?: string;
  contentStyle?: CSSProperties;
  /** Whether to show the top-right close button on desktop DialogContent. */
  showCloseButton?: boolean;
}

export function AdaptiveModalSheet({
  header: headerProp,
  headerClassName,
  title,
  visible,
  onClose,
  onDismiss,
  children,
  footer,
  footerClassName,
  testID,
  desktopMaxWidth,
  desktopHeight,
  tallOnCompact = false,
  autoFocusOnCompact = false,
  returnFocusRef,
  dismissable = true,
  keyboard,
  scrollable = true,
  contentClassName,
  contentStyle,
  bodyClassName,
  showCloseButton = true,
}: AdaptiveModalSheetProps) {
  const header = useMemo<SheetHeader>(
    () => headerProp ?? { title: title ?? "" },
    [headerProp, title],
  );
  const isMobile = useIsCompactFormFactor();
  const onDismissRef = useRef(onDismiss);
  onDismissRef.current = onDismiss;
  const wasVisibleRef = useRef(visible);

  // The dialog has no "closed and gone" event; report it once the exit animation is over.
  useEffect(() => {
    const wasVisible = wasVisibleRef.current;
    wasVisibleRef.current = visible;
    if (visible || !wasVisible || isMobile) return;
    const timeout = window.setTimeout(() => onDismissRef.current?.(), EXIT_DURATION_MS);
    return () => window.clearTimeout(timeout);
  }, [isMobile, visible]);

  // Radix returns focus to a DialogTrigger, and these dialogs open from state without one; on close
  // focus goes back to what had it when the dialog opened. Captured before the dialog moves focus.
  const openerRef = useRef<Element | null>(null);
  useLayoutEffect(() => {
    if (visible) openerRef.current = document.activeElement;
  }, [visible]);
  const handleCloseAutoFocus = useCallback(
    (event: Event) => {
      const opener = returnFocusRef?.current ?? openerRef.current;
      if (opener instanceof HTMLElement && opener.isConnected && opener !== document.body) {
        event.preventDefault();
        opener.focus();
      }
      if (isMobile && !visible) onDismissRef.current?.();
    },
    [isMobile, returnFocusRef, visible],
  );

  const handleOpenChange = useCallback(
    (open: boolean) => {
      if (!open && dismissable) onClose();
    },
    [dismissable, onClose],
  );
  const handleKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLElement>) => {
      if (event.defaultPrevented) return;
      if (!keyboard || typeof keyboard !== "object" || !keyboard.onKeyDown) return;
      if (
        event.target instanceof Element &&
        event.target.closest(
          '[data-testid="combobox-desktop-container"], [data-testid="combobox-sheet"], [data-radix-popper-content-wrapper]',
        )
      ) {
        return;
      }
      if (keyboard.keys && !keyboard.keys.includes(event.key)) return;
      if (keyboard.onKeyDown(event.nativeEvent)) {
        event.preventDefault();
      }
    },
    [keyboard],
  );
  const desktopStyle = useMemo(
    () => ({ maxWidth: desktopMaxWidth ?? 520, height: desktopHeight }),
    [desktopHeight, desktopMaxWidth],
  );
  // An autoFocus header search takes focus on open; otherwise shadcn's default.
  const autoFocusSearch = Boolean(header.search?.autoFocus);
  const handleOpenAutoFocus = useCallback(
    (event: Event) => {
      if (!autoFocusSearch || !(event.currentTarget instanceof HTMLElement)) return;
      const field = event.currentTarget.querySelector<HTMLElement>("[data-sheet-search] input");
      if (!field) return;
      event.preventDefault();
      field.focus();
    },
    [autoFocusSearch],
  );

  const body = (
    <div
      className={cn(
        "flex min-h-0 flex-1 flex-col gap-4",
        scrollable ? "overflow-y-auto *:shrink-0" : "overflow-hidden",
        bodyClassName,
        contentClassName,
      )}
      style={contentStyle}
    >
      {children}
    </div>
  );

  if (isMobile) {
    return (
      <Drawer
        open={visible}
        onOpenChange={handleOpenChange}
        dismissible={dismissable}
        autoFocus={autoFocusOnCompact}
      >
        <DrawerContent
          className={tallOnCompact ? "h-[80dvh] min-h-0" : undefined}
          data-testid={testID}
          aria-describedby={undefined}
          onCloseAutoFocus={handleCloseAutoFocus}
          onKeyDown={handleKeyDown}
        >
          <DrawerHeader className={headerClassName}>
            <SheetHeaderRow header={header} Title={DrawerTitle} Description={DrawerDescription} />
            {header.search ? <SheetSearchField search={header.search} /> : null}
          </DrawerHeader>
          <div
            className={cn(
              "flex min-h-0 flex-1 flex-col px-4",
              footer ? "pb-4" : "pb-[max(1rem,env(safe-area-inset-bottom))]",
            )}
          >
            {body}
          </div>
          {footer ? (
            <DrawerFooter
              className={cn("pb-[max(1rem,env(safe-area-inset-bottom))]", footerClassName)}
            >
              {footer}
            </DrawerFooter>
          ) : null}
        </DrawerContent>
      </Drawer>
    );
  }

  return (
    <Dialog open={visible} onOpenChange={handleOpenChange}>
      <DialogContent
        data-testid={testID}
        aria-describedby={undefined}
        onOpenAutoFocus={handleOpenAutoFocus}
        onCloseAutoFocus={handleCloseAutoFocus}
        onKeyDown={handleKeyDown}
        showCloseButton={showCloseButton}
        className="flex max-h-[85vh] flex-col"
        style={desktopStyle}
      >
        <DialogHeader className={cn(showCloseButton && "pr-8", headerClassName)}>
          <SheetHeaderRow header={header} Title={DialogTitle} Description={DialogDescription} />
          {header.search ? <SheetSearchField search={header.search} /> : null}
        </DialogHeader>
        {body}
        {footer ? <DialogFooter className={footerClassName}>{footer}</DialogFooter> : null}
      </DialogContent>
    </Dialog>
  );
}
