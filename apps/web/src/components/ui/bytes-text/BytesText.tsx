"use client";

import { BodyText } from "../body-text";
import type { Options } from "@stryke/string-format/pretty-bytes";
import { prettyBytes } from "@stryke/string-format/pretty-bytes";
import type { GetProps } from "@tamagui/core";
import { createStyledHOC } from "@tamagui/core";

type BytesTextExtraProps = Options & {
  locale?: string;
};

export const BytesText = createStyledHOC(
  BodyText,
  (
    { children, ...props }: GetProps<typeof BodyText> & BytesTextExtraProps,
    forwardedRef
  ) => {
    let value = Number(children);
    if (Number.isNaN(value)) {
      value = 0;
    }

    return (
      <BodyText ref={forwardedRef} {...props}>
        {prettyBytes(value)}
      </BodyText>
    );
  }
);

export type BytesTextProps = GetProps<typeof BytesText>;
