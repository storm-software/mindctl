export const writeClipboard = async (text: string | Promise<string>) => {
  const clipboard =
    typeof navigator === "undefined" ? undefined : navigator.clipboard;
  // Start the write during the press, before a fetch loses Safari's user activation.
  if (
    typeof text !== "string" &&
    clipboard?.write &&
    typeof ClipboardItem !== "undefined"
  ) {
    await clipboard.write([
      new ClipboardItem({
        "text/plain": text.then(
          value => new Blob([value], { type: "text/plain" })
        )
      })
    ]);
    return;
  }

  const value = await text;
  if (clipboard?.writeText) {
    await clipboard.writeText(value);
    return;
  }

  if (typeof document === "undefined") {
    throw new TypeError(
      "Clipboard access is not available in this environment."
    );
  }

  const textarea = document.createElement("textarea");
  textarea.value = value;
  textarea.style.position = "fixed";
  textarea.style.opacity = "0";
  document.body.append(textarea);
  try {
    textarea.select();
    if (!document.execCommand("copy")) {
      throw new Error("The browser rejected the clipboard operation.");
    }
  } finally {
    textarea.remove();
  }
};
