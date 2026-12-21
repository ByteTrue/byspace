// Port of archive/expo-app:packages/app/src/components/diff-stat.tsx: "+12 -3" in the status colours.
import { cn } from "cn";
import { formatDiffCount } from "@/git/file-header-presentation";

export function DiffStat({
  additions,
  deletions,
  testID,
  className,
}: {
  additions: number;
  deletions: number;
  testID?: string;
  className?: string;
}) {
  return (
    <span
      className={cn("flex h-5 shrink-0 items-center gap-1 text-xs font-normal", className)}
      data-testid={testID}
    >
      <span className="text-status-success">+{formatDiffCount(additions)}</span>
      <span className="text-status-danger">-{formatDiffCount(deletions)}</span>
    </span>
  );
}
