import * as DocumentPicker from "expo-document-picker";
import type { PickNativeFilesOptions } from "./pickNativeFiles";

export type { PickNativeFilesOptions };

// Not `fetch`, which Expo replaces with one that only loads `http(s)` URLs.
const readBlob = async (uri: string) =>
  new Promise<Blob>((resolve, reject) => {
    const request = new XMLHttpRequest();
    request.onload = () => resolve(request.response as Blob);
    request.onerror = () => reject(new Error("The file could not be read."));
    request.responseType = "blob";
    request.open("GET", uri);
    request.send();
  });

/**
 * Opens the system's file picker and resolves to the picked files, or to none
 * if it was dismissed. Each keeps its `uri`, to preview it from.
 */
export const pickNativeFiles = async ({
  accept,
  multiple = true
}: PickNativeFilesOptions = {}): Promise<File[]> => {
  const types = accept
    ?.split(",")
    .map(type => type.trim())
    .filter(Boolean);
  const { assets } = await DocumentPicker.getDocumentAsync({
    multiple,
    // The system filters by MIME type only, so with an extension (`.pdf`) it
    // offers every file.
    type:
      types?.length && types.every(type => type.includes("/")) ? types : "*/*"
  });

  return Promise.all(
    (assets ?? []).map(async ({ uri, name, mimeType, lastModified }) =>
      Object.assign(
        new File([await readBlob(uri)], name, {
          type: mimeType,
          lastModified
        }),
        { uri }
      )
    )
  );
};
