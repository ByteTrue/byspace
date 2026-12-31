export function captureMode(canSelect: boolean, capturePage?: (id: string) => Promise<string>) {
  if (canSelect) return "element";
  return capturePage ? "page" : null;
}

export async function copyVisiblePage(
  confirm: () => Promise<boolean>,
  capture: () => Promise<string>,
  write: (png: string) => Promise<void>,
  edit: (png: string) => Promise<string | null>,
) {
  let png: string;
  try {
    if (!(await confirm())) return "cancelled";
    png = await capture();
    if (!png) return "captureFailed";
    const result = await edit(png);
    if (!result) return "cancelled";
    png = result;
  } catch {
    return "captureFailed";
  }
  try {
    await write(png);
    return "copied";
  } catch {
    return "writeFailed";
  }
}
