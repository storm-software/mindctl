// What `FileViewer`'s Word, spreadsheet and PPTX renderers open. Not binary
// `.ppt` (`application/vnd.ms-powerpoint`), which needs File Viewer's
// separate PPT renderer and assets, and not CSV/TSV, which read fine as text.
const OFFICE_EXTENSION =
  /\.(?:doc[mx]?|dot[mx]?|odt|odp|xls[bmx]?|xlt[mx]?|xlam?|ods|fods|ppt[mx]|pot[mx]|pps[mx])$/i;
const OFFICE_MIME_TYPE =
  /officedocument|msword|ms-excel|ms-powerpoint\.|opendocument\.(?:text|spreadsheet|presentation)/i;

/**
 * Whether `FileViewer` can open a file, judged by its name's extension or its
 * MIME type.
 *
 * @remarks
 * Kept apart from `FileViewer` so it can be imported (from
 * `@cyclone-ui/file-viewer/isOfficeFile`) without loading the viewer.
 */
export const isOfficeFile = (name?: string, mimeType?: string) =>
  OFFICE_EXTENSION.test(name ?? "") || OFFICE_MIME_TYPE.test(mimeType ?? "");
