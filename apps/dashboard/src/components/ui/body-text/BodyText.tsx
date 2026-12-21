"use client";

import type { GetProps, TamaguiElement } from "@tamagui/core";
import { createStyledHOC, styled } from "@tamagui/core";
import { SizableText } from "@tamagui/text";
import type { ForwardedRef } from "react";

export const BodyTextBase = styled(SizableText, {
  displayName: "BodyText",
  render: "p",
  color: "ink",
  fontFamily: "body",
  size: "md",
  fontWeight: "normal"
});

export const BodyText = createStyledHOC(
  BodyTextBase,
  (
    { color, ...props }: GetProps<typeof BodyTextBase>,
    forwardedRef: ForwardedRef<TamaguiElement>
  ) => (
    // `ink` stays a style default, even for `color={undefined}`: as a prop it
    // would beat the color a `styled(BodyText)` layer passes down as a class
    // (a field's error message showed in `ink`, not its theme's color).
    <BodyTextBase
      ref={forwardedRef}
      {...props}
      {...(color === undefined ? undefined : { color })}
    />
  ),
  { displayName: "BodyText" }
);

export type BodyTextProps = GetProps<typeof BodyText>;
