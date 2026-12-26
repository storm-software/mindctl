import { PdfIcon } from "../icons/vectors";
import { createStyledHOC, View } from "@tamagui/core";
import type {
  PdfDocumentDisplayProps,
  PdfDocumentDisplay as WebPdfDocumentDisplay
} from "./PdfDocumentDisplay";

export type { PdfDocumentDisplayProps } from "./PdfDocumentDisplay";

// react-pdf (pdf.js) renders into the DOM, and pdf.js's build doesn't even
// parse on Hermes, so native shows the PDF icon the web version shows while a
// document loads.
export const PdfDocumentDisplay: typeof WebPdfDocumentDisplay = createStyledHOC(
  View,
  (
    {
      src: _src,
      onLoadProgress: _onLoadProgress,
      onLoadSuccess: _onLoadSuccess,
      onLoadError: _onLoadError,
      pageNumber: _pageNumber,
      pageProps: _pageProps,
      hideContextMenu: _hideContextMenu,
      ...props
    }: PdfDocumentDisplayProps,
    forwardedRef
  ) => (
    <View ref={forwardedRef} {...props}>
      <PdfIcon width="100%" height="100%" />
    </View>
  )
);
