"use client";

import type { GetProps } from "@tamagui/core";
import { createStyledHOC, styled } from "@tamagui/core";
import { LinearGradient } from "@tamagui/linear-gradient";
import { YStack } from "@tamagui/stacks";

// `LinearGradient` is not a plain styled view; v3 `styled()` only keeps style
// defaults for it, so the gradient geometry is passed as props at the call site.
const OverlayGradientTop = styled(LinearGradient, {
  displayName: "OverlayGradient",
  transition: "400ms",
  pointerEvents: "auto",
  opacity: "0.25 enter:0 exit:0",
  position: "absolute",
  inset: 0,
  zIndex: "20"
});

const OverlayGradientBottom = styled(LinearGradient, {
  displayName: "OverlayGradientBottom",
  transition: "500ms",
  pointerEvents: "auto",
  opacity: "0.65 enter:0 exit:0",
  position: "absolute",
  inset: 0,
  zIndex: "10"
});

// No `filter` / `backdropFilter` on these layers: the blurs changed nothing
// visible (the page behind stayed sharp) but cut the page to a few frames a
// second while a modal opened over the animated background.
const OverlayFrame = styled(YStack, {
  displayName: "Overlay",
  transition: "200ms",
  pointerEvents: "auto",
  opacity: "0.75 enter:0 exit:0",
  backgroundColor: "backdrop",
  position: "absolute",
  inset: 0
});

export const Overlay = createStyledHOC(
  OverlayFrame,
  ({ children, ...props }, forwardedRef) => {
    return (
      <OverlayFrame ref={forwardedRef} {...props}>
        <OverlayGradientBottom
          start={[1, 0]}
          end={[0, 1]}
          colors={["backdrop", "transparent"]}
          locations={[1.0, 0.0]}
        />
        <OverlayGradientTop
          start={[0, 0]}
          end={[1, 1]}
          colors={["backdrop", "transparent"]}
          locations={[0.0, 1.0]}
        />
        {children}
      </OverlayFrame>
    );
  },
  {
    displayName: "Overlay"
  }
);

export type OverlayProps = GetProps<typeof Overlay>;
