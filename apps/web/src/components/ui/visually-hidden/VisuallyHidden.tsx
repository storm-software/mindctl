"use client";

import { styled, View } from "@tamagui/core";

export const VisuallyHidden = styled(View, {
  variants: {
    preserveDimensions: {
      true: {
        position: "relative",
        width: "auto",
        height: "auto"
      }
    },

    visible: {
      true: {
        position: "relative",
        width: "auto",
        height: "auto",
        margin: 0,
        zIndex: "0",
        overflow: "visible",
        opacity: 1,
        pointerEvents: "auto"
      },
      false: {
        position: "absolute",
        width: 1,
        height: 1,
        margin: -1,
        zIndex: -10000,
        overflow: "hidden",
        opacity: 0.00000001,
        pointerEvents: "none"
      }
    },

    animate: {
      true: {
        transition: "200ms"
      }
    }
  } as const,

  defaultVariants: {
    visible: false
  }
});

// @tamagui/core checks for this in spacing
(VisuallyHidden as any).isVisuallyHidden = true;
