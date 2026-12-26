import type { DropzoneOptions } from "react-dropzone";

export type MediaTypeOptions = "All" | "Videos" | "Images" | "Audios";
export const MediaTypeOptions = {
  All: "All" as MediaTypeOptions,
  Videos: "Videos" as MediaTypeOptions,
  Images: "Images" as MediaTypeOptions,
  Audios: "Audios" as MediaTypeOptions
};

export type DropZoneOptionsCustom<
  TMediaTypeOptions extends MediaTypeOptions[]
> = Omit<DropzoneOptions, "accept"> & {
  // native only
  onOpen: DropzoneOptions["onDrop"];
  // native only
  allowsEditing?: boolean;
  mediaTypes?: TMediaTypeOptions;
};
