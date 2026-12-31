import * as Clipboard from "expo-clipboard";

export async function copyToClipboard(text: string): Promise<void> {
  // Expo's web fallback treats execCommand returning false as success. Keep an
  // explicit refusal from the browser instead of retrying a denied write.
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    return navigator.clipboard.writeText(text);
  }
  if (!(await Clipboard.setStringAsync(text))) throw new Error("Clipboard write failed");
}
