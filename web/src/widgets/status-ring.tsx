// Port of archive/expo-app:packages/app/src/components/status-ring: the running ring, cut out of whatever it
// sits on so it reads over an icon.
import { memo, useLayoutEffect, useRef } from "react";
import type { SurfaceBackdrop } from "@/styles/surface-backdrop";
import { cn } from "cn";

// Geometry from archive/expo-app:packages/app/src/components/status-ring/geometry.ts: a 6px dot inside a 1.5px
// ring with a 1.5px gap, turning once every 900ms.
const RING_PERIOD_MS = 900;

/** The running indicator: a faint track with a turning arc around a dot, all rings in step. */
export function StatusRingGlyph({ className }: { className?: string }) {
  const arcRef = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    const arc = arcRef.current;
    if (!arc) return;
    const animation = arc.animate(
      [{ transform: "rotate(0deg)" }, { transform: "rotate(360deg)" }],
      {
        duration: RING_PERIOD_MS,
        easing: "linear",
        iterations: Number.POSITIVE_INFINITY,
      },
    );
    // One shared timeline origin keeps every ring on the page at the same angle.
    animation.startTime = 0;
    return () => animation.cancel();
  }, []);
  return (
    <span
      className={cn("relative inline-flex size-3 shrink-0 items-center justify-center", className)}
      data-testid="status-ring"
    >
      <span className="absolute inset-0 rounded-full border-[1.5px] border-status-dot-running opacity-30" />
      <span
        ref={arcRef}
        className="absolute inset-0 rounded-full border-[1.5px] border-transparent border-t-status-dot-running opacity-90"
      />
      <span className="size-1.5 rounded-full bg-status-dot-running" />
    </span>
  );
}

const BACKDROP_CLASS: Record<string, string> = {
  surface0: "bg-background",
  surface1: "bg-card",
  surfaceSidebar: "bg-sidebar",
};

export interface StatusRingProps {
  backdrop?: SurfaceBackdrop;
}

export const StatusRing = memo(function StatusRing({ backdrop = "surface0" }: StatusRingProps) {
  return (
    <span className={cn("inline-flex rounded-full", BACKDROP_CLASS[backdrop] ?? "bg-background")}>
      <StatusRingGlyph />
    </span>
  );
});
