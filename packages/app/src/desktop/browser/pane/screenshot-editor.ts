interface Point {
  x: number;
  y: number;
}
type Rect = Point & { w: number; h: number };
interface Edit {
  rect: Rect;
  crop: boolean;
}
type Labels = Record<"title" | "crop" | "box" | "undo" | "copy" | "cancel", string>;

// The only input is an already confirmed PNG. Coordinates stay in original image
// pixels so repeated crops never resample or enlarge the undo history.
export async function editScreenshot(png: string, labels: Labels, signal: AbortSignal) {
  const image = new Image();
  image.src = "data:image/png;base64," + png;
  await image.decode();
  if (signal.aborted) return null;
  const dialog = document.createElement("dialog");
  dialog.setAttribute("aria-label", labels.title);
  dialog.style.cssText =
    "margin:auto;padding:16px;border:1px solid #525866;border-radius:12px;background:#191c22;color:white;max-width:94vw;max-height:94vh;box-sizing:border-box;overflow:auto";
  const toolbar = document.createElement("div");
  toolbar.style.cssText =
    "display:flex;align-items:center;flex-wrap:wrap;gap:8px;margin-bottom:12px;font:14px system-ui";
  const canvas = document.createElement("canvas");
  canvas.style.cssText =
    "display:block;margin:auto;max-width:85vw;max-height:70vh;touch-action:none;cursor:crosshair";
  canvas.setAttribute("aria-label", labels.title);
  const ctx = canvas.getContext("2d");
  if (!ctx) throw new Error("Canvas unavailable");
  const history: Edit[] = [];
  let view: Rect = { x: 0, y: 0, w: image.width, h: image.height };
  let drag: { id: number; start: Point } | undefined;
  let cropping = true;
  const button = (label: string, action: () => void) => {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = label;
    b.style.cssText =
      "font:inherit;padding:7px 12px;color:white;background:#383e4b;border:0;border-radius:6px;cursor:pointer";
    b.addEventListener("click", action);
    toolbar.append(b);
    return b;
  };
  const tool = (crop: boolean) => {
    cropping = crop;
    for (const [b, active] of [
      [cropButton, crop],
      [boxButton, !crop],
    ] as const) {
      b.setAttribute("aria-pressed", String(active));
      b.style.background = active ? "#285eb8" : "#383e4b";
    }
  };
  const cropButton = button(labels.crop, () => tool(true));
  const boxButton = button(labels.box, () => tool(false));
  const undo = button(labels.undo, () => {
    history.pop();
    render();
  });
  const size = document.createElement("span");
  size.style.cssText = "margin-inline:auto;font-variant-numeric:tabular-nums;color:#bdc8da";
  toolbar.append(size);
  dialog.append(toolbar, canvas);
  function render(preview?: Rect) {
    const latest = history.findLast((edit) => edit.crop);
    view = latest?.rect ?? { x: 0, y: 0, w: image.width, h: image.height };
    if (canvas.width !== view.w || canvas.height !== view.h) {
      canvas.width = view.w;
      canvas.height = view.h;
    }
    ctx!.clearRect(0, 0, view.w, view.h);
    ctx!.drawImage(image, -view.x, -view.y);
    const outline = (r: Rect) => ctx!.strokeRect(r.x - view.x, r.y - view.y, r.w, r.h);
    ctx!.strokeStyle = "#ff354f";
    ctx!.lineWidth = Math.max(3, Math.round(image.width / 480));
    for (const edit of history) if (!edit.crop) outline(edit.rect);
    if (preview) {
      if (cropping) {
        ctx!.fillStyle = "rgba(0,0,0,.52)";
        ctx!.beginPath();
        ctx!.rect(0, 0, view.w, view.h);
        ctx!.rect(preview.x - view.x, preview.y - view.y, preview.w, preview.h);
        ctx!.fill("evenodd");
        ctx!.strokeStyle = "white";
        ctx!.lineWidth = 2;
      }
      outline(preview);
    }
    const dimensions = preview ?? view;
    size.textContent = dimensions.w + " × " + dimensions.h;
    undo.disabled = !history.length;
    undo.style.opacity = undo.disabled ? "0.45" : "1";
  }
  const point = (event: PointerEvent) => {
    const bounds = canvas.getBoundingClientRect();
    const scale = (v: number, max: number) => Math.round(Math.max(0, Math.min(1, v)) * max);
    return {
      x: view.x + scale((event.clientX - bounds.left) / bounds.width, view.w),
      y: view.y + scale((event.clientY - bounds.top) / bounds.height, view.h),
    };
  };
  canvas.addEventListener("pointerdown", (e) => {
    if (drag || e.button !== 0) return;
    canvas.setPointerCapture(e.pointerId);
    drag = { id: e.pointerId, start: point(e) };
  });
  const updateDrag = (e: PointerEvent) => {
    if (drag?.id !== e.pointerId) return;
    const a = drag.start,
      b = point(e);
    const rect = {
      x: Math.min(a.x, b.x),
      y: Math.min(a.y, b.y),
      w: Math.abs(a.x - b.x),
      h: Math.abs(a.y - b.y),
    };
    if (e.type === "pointermove") return render(rect);
    drag = undefined;
    if (rect.w >= 2 && rect.h >= 2) history.push({ rect, crop: cropping });
    render();
  };
  canvas.addEventListener("pointermove", updateDrag);
  canvas.addEventListener("pointerup", updateDrag);
  canvas.addEventListener("lostpointercapture", () => {
    if (drag) {
      drag = undefined;
      render();
    }
  });
  tool(true);
  render();
  return new Promise<string | null>((resolve, reject) => {
    const close = () => dialog.close();
    button(labels.cancel, close);
    const copy = button(labels.copy, () => {
      if (drag) return;
      try {
        const data = history.length ? canvas.toDataURL("image/png").split(",")[1] : png;
        if (!data) throw new Error("PNG encoding failed");
        resolve(data);
      } catch (error) {
        reject(error);
      }
      close();
    });
    copy.style.background = "#167456";
    dialog.addEventListener(
      "close",
      () => {
        signal.removeEventListener("abort", close);
        dialog.remove();
        resolve(null);
      },
      { once: true },
    );
    document.body.append(dialog);
    dialog.showModal();
    signal.addEventListener("abort", close, { once: true });
  });
}
