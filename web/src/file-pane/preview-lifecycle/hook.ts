import { useEffect, useState, useSyncExternalStore } from "react";
import type { LiveFileSnapshot } from "../live-file/model";
import {
  createFilePanePreview,
  FilePreviewLifecycleModel,
  type FilePreviewLifecycleSnapshot,
} from "./model";

/** Bridges the raw-file owner to the preview preparation owner. */
export function useFilePreview(input: {
  serverId: string;
  targetKey: string | null;
  liveFileSnapshot: LiveFileSnapshot;
}): FilePreviewLifecycleSnapshot {
  const [model] = useState(
    () => new FilePreviewLifecycleModel(createFilePanePreview, input.serverId),
  );
  const snapshot = useSyncExternalStore(model.subscribe, model.getSnapshot, model.getSnapshot);
  const { targetKey, liveFileSnapshot } = input;

  useEffect(() => () => model.close(), [model]);

  useEffect(() => {
    model.setSource({ targetKey, liveFileSnapshot });
  }, [liveFileSnapshot, model, targetKey]);

  return snapshot;
}
