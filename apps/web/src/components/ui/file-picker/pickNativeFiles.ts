export interface PickNativeFilesOptions {
  /** The file types to offer, as in an `<input type="file">`. */
  accept?: string;
  /** Whether more than one file can be picked. @defaultValue true */
  multiple?: boolean;
}

/**
 * Opens the system's file picker on native and resolves to the picked files,
 * or to none if it was dismissed. The web picks files with an
 * `<input type="file">`, so here it resolves to none.
 */
export const pickNativeFiles = async (
  _options?: PickNativeFilesOptions
): Promise<File[]> => [];
