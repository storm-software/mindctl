"use client";

import * as DropZone from "react-dropzone";
import type {
  DropZoneOptionsCustom,
  MediaTypeOptions
} from "./file-picker-types";

export function useDropZone<TMediaTypeOptions extends MediaTypeOptions[]>(
  options: DropZoneOptionsCustom<TMediaTypeOptions>
) {
  const accept = options.mediaTypes
    ?.map(mediaType => mimTypes[mediaType])
    .reduce((a, b) => ({ ...a, ...b }));

  return DropZone.useDropzone({ ...options, accept: accept ?? { "*/*": [] } });
}

const mimTypes = {
  Images: {
    "image/*": []
  },
  Videos: {
    "video/*": []
  },
  Audios: {
    "audio/*": []
  },
  All: {
    "*/*": []
  }
};
