import { originalPreview } from "@/desktop/attachments/preview-image";
import { useEffect, useMemo, useState } from "react";
import { isWeb } from "@/constants/platform";
import { usePointerCapabilities } from "@/hooks/pointer-capabilities";
import { getDesktopWindowChromeMode } from "@/desktop/host";
import { saveBrowserBlob } from "@/utils/save-local-file";
import { ImageMenuSurface } from "./index";

type ImageAction = (action: "copy" | "save", blob: Blob, fileName?: string) => Promise<void>;

const deliver: ImageAction = async (action, blob, fileName) => {
  if (action === "copy") {
    await navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
  } else {
    saveBrowserBlob(blob, fileName ?? "image-snapshot.png");
  }
};

export function WindowsImageMenu() {
  if (
    !isWeb ||
    typeof window === "undefined" ||
    window.top !== window ||
    window.location.origin !== "http://wails.localhost" ||
    getDesktopWindowChromeMode() !== "native-windows"
  )
    return null;
  return <RenderedImageMenu onAction={deliver} />;
}

// Limit the RGBA canvas to 64 MiB before PNG encoding.
const maxPixels = 16_777_216;

function eligible(image: HTMLImageElement) {
  const src = image.currentSrc;
  return (
    image.isConnected &&
    image.complete &&
    image.naturalWidth > 0 &&
    image.naturalHeight > 0 &&
    image.naturalWidth * image.naturalHeight <= maxPixels &&
    (/^data:image\/(png|jpeg|webp|gif);base64,/i.test(src) ||
      src.startsWith("blob:" + location.origin + "/"))
  );
}

interface ImageSelection {
  image: HTMLImageElement;
  source: string;
  original: ReturnType<typeof originalPreview>;
  x: number;
  y: number;
}

// Only the already decoded frame. Never fetch or navigate to the source URL.
function checkSelection({ image, source }: ImageSelection) {
  if (!navigator.userActivation?.isActive) throw new Error("Image action requires user input");
  if (!eligible(image) || image.currentSrc !== source) throw new Error("Image changed");
}

async function pixels(selection: ImageSelection) {
  checkSelection(selection);
  const { image } = selection;
  const canvas = document.createElement("canvas");
  canvas.width = image.naturalWidth;
  canvas.height = image.naturalHeight;
  const context = canvas.getContext("2d");
  if (!context) throw new Error("Image conversion unavailable");
  context.drawImage(image, 0, 0, canvas.width, canvas.height);
  const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/png"));
  if (!blob) throw new Error("Image conversion failed");
  return blob;
}

export function RenderedImageMenu({ onAction }: { onAction: ImageAction }) {
  const { finePointer } = usePointerCapabilities();
  const [selection, setSelection] = useState<ImageSelection | null>(null);
  useEffect(() => {
    if (!finePointer) {
      setSelection(null);
      return;
    }
    function open(event: MouseEvent) {
      const image = event.target;
      if (
        !event.isTrusted ||
        event.defaultPrevented ||
        !(image instanceof HTMLImageElement) ||
        image.isContentEditable ||
        !eligible(image)
      )
        return;
      event.preventDefault();
      setSelection({
        image,
        source: image.currentSrc,
        original: originalPreview(image.currentSrc),
        x: event.clientX,
        y: event.clientY,
      });
    }
    document.addEventListener("contextmenu", open);
    return () => document.removeEventListener("contextmenu", open);
  }, [finePointer]);
  const menu = useMemo(() => {
    if (!selection) return null;
    const anchorRect = { x: selection.x, y: selection.y, width: 0, height: 0 };
    const close = () => setSelection(null);
    const copy = async () => onAction("copy", await pixels(selection));
    const save = async () => {
      if (selection.original) {
        checkSelection(selection);
        return onAction("save", selection.original.blob(), selection.original.name);
      }
      return onAction("save", await pixels(selection), "image-snapshot.png");
    };
    return {
      anchorRect,
      onClose: close,
      onCopy: copy,
      onSave: save,
      snapshot: !selection.original,
    };
  }, [selection, onAction]);
  if (!menu || !finePointer) return null;
  return <ImageMenuSurface open {...menu} />;
}
