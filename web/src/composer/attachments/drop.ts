import { getMimeTypeFromPath, isRasterImageFile } from "@/attachments/file-types";
import type { PickedFile } from "@/attachments/picked-file";
import type { DroppedItem } from "@/attachments/file-drop/types";

export async function droppedItemsToPickedFiles(items: DroppedItem[]): Promise<PickedFile[]> {
  const files: PickedFile[] = [];

  for (const item of items) {
    if (isRasterImageFile(item.file)) continue;
    files.push({
      fileName: item.file.name,
      mimeType: item.file.type || getMimeTypeFromPath(item.file.name),
      bytes: new Uint8Array(await item.file.arrayBuffer()),
    });
  }

  return files;
}
