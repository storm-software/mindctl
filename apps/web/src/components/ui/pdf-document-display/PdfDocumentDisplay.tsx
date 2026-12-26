"use client";

import { Spinner } from "../spinner";
import { PdfIcon } from "../icons/vectors";
import { VisuallyHidden } from "../visually-hidden";
import { isString } from "@stryke/type-checks/is-string";
import type { FileResult } from "@stryke/types/file";
import type { ViewProps } from "@tamagui/core";
import { createStyledHOC, styled, View } from "@tamagui/core";
import { useCallback, useEffect, useMemo, useState } from "react";
import type { PageProps } from "react-pdf";
import { Document, Page, pdfjs } from "react-pdf";
import type {
  DocumentCallback,
  OnDocumentLoadError,
  OnDocumentLoadProgress,
  OnDocumentLoadSuccess
} from "react-pdf/dist/esm/shared/types.js";
pdfjs.GlobalWorkerOptions.workerSrc = new URL(
  "pdfjs-dist/build/pdf.worker.min.mjs",
  import.meta.url
).toString();

const StyledPdfIcon = styled(PdfIcon, {
  transition: "200ms",
  height: "100%",
  width: "100%",
  position: "absolute",
  top: 0,
  left: 0,
  zIndex: "20",
  variants: {
    visible: {
      true: {
        opacity: 1
      },
      false: {
        opacity: 0
      }
    }
  },
  defaultVariants: {
    visible: true
  }
});

interface PdfDocumentDisplayExtraProps {
  src: FileResult | string;
  onLoadProgress?: OnDocumentLoadProgress;
  onLoadSuccess?: OnDocumentLoadSuccess;
  onLoadError?: OnDocumentLoadError;
  pageNumber?: number;
  /** Extra props forwarded to the rendered react-pdf `Page`. */
  pageProps?: Omit<PageProps, "pageNumber">;
  hideContextMenu?: boolean;
}

export type PdfDocumentDisplayProps = PdfDocumentDisplayExtraProps & ViewProps;

export const PdfDocumentDisplay = createStyledHOC(
  View,
  (
    {
      src,
      onLoadProgress,
      onLoadSuccess,
      onLoadError,
      pageNumber = 1,
      pageProps,
      hideContextMenu = false,
      ...props
    }: PdfDocumentDisplayProps,
    forwardedRef
  ) => {
    useEffect(() => {
      const handleContextMenu = (event: MouseEvent) => {
        event.preventDefault();
      };

      if (hideContextMenu) {
        document.addEventListener("contextmenu", handleContextMenu);
      }

      return () => {
        if (hideContextMenu) {
          document.removeEventListener("contextmenu", handleContextMenu);
        }
      };
    }, [hideContextMenu]);

    const [loading, setLoading] = useState<boolean>(true);
    const [error, setError] = useState<Error | null>(null);

    const handleLoadError = useCallback(
      (error: Error) => {
        // eslint-disable-next-line no-console
        console.error(error);

        setError(error);
        setLoading(false);
        onLoadError?.(error);
      },
      [onLoadError, setError, setLoading]
    );
    const handleLoadSuccess = useCallback(
      (document: DocumentCallback) => {
        setLoading(false);
        onLoadSuccess?.(document);
      },
      [onLoadSuccess, setLoading]
    );

    const file = useMemo(
      () => (isString(src) ? { url: src } : src.file),
      [src]
    );

    return (
      <View ref={forwardedRef} {...props}>
        <VisuallyHidden visible={loading || error !== null} animate={true}>
          <Spinner
            theme="accent"
            size="large"
            position="absolute"
            top="35%"
            margin="auto"
            zIndex="30"
          />

          <StyledPdfIcon visible={loading || error !== null} />
        </VisuallyHidden>

        <VisuallyHidden visible={!loading && !error} animate={true}>
          <Document
            file={file}
            onLoadProgress={onLoadProgress}
            onLoadSuccess={handleLoadSuccess}
            onLoadError={handleLoadError}>
            <Page {...pageProps} pageNumber={pageNumber} />
          </Document>
        </VisuallyHidden>
      </View>
    );
  }
);
