export function captureMode(canSelect: boolean, capturePage?: (id: string) => Promise<string>) {
  if (canSelect) return "element";
  return capturePage ? "page" : null;
}

export async function copyVisiblePage(
  confirm: () => Promise<boolean>,
  capture: () => Promise<string>,
  write: (png: string) => Promise<void>,
) {
  if (!(await confirm())) return;
  await write(await capture());
}
