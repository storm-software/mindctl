"use client";

import NumberFlow from "@number-flow/react";
import type { GetProps } from "@tamagui/core";
import { createStyledHOC, styled } from "@tamagui/core";
import { SizableText } from "@tamagui/text";

// SizableText defaults `color` to the "color" theme key, which the Cyclone
// themes don't define; match BodyText instead.
const NumberTextFrame: typeof SizableText = styled(SizableText, {
  displayName: "NumberText",
  color: "ink"
});

export const NumberText: typeof SizableText = createStyledHOC(
  NumberTextFrame,
  ({ children, ...props }, forwardedRef) => {
    let value = Number(children);
    if (Number.isNaN(value)) {
      value = 0;
    }

    return (
      <NumberTextFrame ref={forwardedRef} {...props}>
        <NumberFlow value={value} />
      </NumberTextFrame>
    );
  }
);

export type NumberTextProps = GetProps<typeof NumberText>;
