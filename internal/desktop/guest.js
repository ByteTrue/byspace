// Fixed operation executed only on an explicitly approved test page.
// Never inspect cookies, form values, file names or arbitrary page text.
// oxlint-disable-next-line no-unused-expressions -- embedded function invoked by the native adapter
(cmd, url, ref, value) => {
  if (
    location.href !== url ||
    document.hidden ||
    document.documentElement.dataset.byspaceTest !== "allow" ||
    document.querySelector(
      'iframe, object, embed, [contenteditable], input[type="password"], [autocomplete]:not([autocomplete="off"])',
    )
  )
    return null;
  if (cmd === "browser_screenshot") return "capture";
  const fields = [...document.querySelectorAll("input[data-byspace-test]")].filter((field) => {
    if (
      !/^[a-zA-Z][a-zA-Z0-9_-]{0,47}$/.test(field.dataset.byspaceTest) ||
      !["text", "file"].includes(field.type) ||
      field.disabled ||
      field.readOnly ||
      field.autocomplete !== "off" ||
      !field.checkVisibility({ opacityProperty: true, visibilityProperty: true })
    )
      return false;
    const r = field.getBoundingClientRect();
    const x = r.left + r.width / 2;
    const y = r.top + r.height / 2;
    return (
      x >= 0 &&
      y >= 0 &&
      x < innerWidth &&
      y < innerHeight &&
      document.elementFromPoint(x, y) === field
    );
  });
  if (cmd === "browser_snapshot") {
    return (
      fields
        .slice(0, 100)
        .map((f) => f.dataset.byspaceTest + " " + f.type)
        .join("\n") || "No visible marked controls"
    );
  }
  const matches = fields.filter((f) => f.dataset.byspaceTest === ref);
  if (matches.length !== 1) return null;
  const field = matches[0];
  if (cmd === "browser_fill" && field.type === "text") {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(field, value);
    field.dispatchEvent(new Event("input", { bubbles: true }));
    field.dispatchEvent(new Event("change", { bubbles: true }));
    return "filled";
  }
  if (cmd === "browser_upload" && field.type === "file") {
    field.focus();
    return "Waiting for the user to select a test file in the focused file control.";
  }
  return null;
};
