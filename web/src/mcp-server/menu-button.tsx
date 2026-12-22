import { useCallback, useState } from "react";
import { Button } from "@/ui/button";

export interface McpMenuItem {
  testID: string;
  label: string;
  description?: string;
  onSelect(): void;
}

export function McpMenuButton({
  triggerTestID,
  label,
  disabled = false,
  items,
}: {
  triggerTestID: string;
  label: string;
  disabled?: boolean;
  items: readonly McpMenuItem[];
}) {
  const [open, setOpen] = useState(false);
  const toggle = useCallback(() => {
    if (!disabled) setOpen((current) => !current);
  }, [disabled]);
  const close = useCallback(() => setOpen(false), []);
  return (
    <div className="relative inline-block">
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={disabled}
        aria-disabled={disabled ? true : undefined}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={toggle}
        data-testid={triggerTestID}
      >
        {label}
      </Button>
      {open ? (
        <div
          role="menu"
          className="absolute right-0 top-full z-50 mt-1 min-w-44 rounded-lg bg-popover p-1 text-popover-foreground shadow-md ring-1 ring-foreground/10"
        >
          {items.map((item) => (
            <McpMenuItemRow key={item.testID} item={item} onClose={close} />
          ))}
        </div>
      ) : null}
    </div>
  );
}

function McpMenuItemRow({ item, onClose }: { item: McpMenuItem; onClose(): void }) {
  const handleSelect = useCallback(() => {
    onClose();
    item.onSelect();
  }, [item, onClose]);
  return (
    <Button
      type="button"
      variant="ghost"
      size="sm"
      role="menuitem"
      className="flex h-auto w-full items-center justify-start rounded-md px-2 py-1.5 text-left text-sm font-normal hover:bg-accent"
      onClick={handleSelect}
      data-testid={item.testID}
    >
      <span className="flex flex-col">
        <span>{item.label}</span>
        {item.description ? (
          <span className="text-xs text-muted-foreground">{item.description}</span>
        ) : null}
      </span>
    </Button>
  );
}
