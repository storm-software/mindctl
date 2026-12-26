import type { ReactNode } from "react";

/** The height of image previews (native has no `vh`). */
export const FILE_PREVIEW_HEIGHT = 400;

// The PDF, Office and media previews are web only, so native shows the
// download message.
export const FileViewerDialogWebPreview = ({
  fallback
}: {
  fallback: ReactNode;
  [prop: string]: unknown;
}) => fallback;
