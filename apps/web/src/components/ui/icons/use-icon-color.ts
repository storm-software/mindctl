import { isWeb, useTheme } from "@tamagui/core";
import { useCurrentColor } from "@tamagui/helpers-tamagui";
import type { SvgProps } from "react-native-svg";

/**
 * Resolve an icon's color. Native has no inherited CSS color, so `currentColor`
 * would paint black there; it uses the theme's `primary` (body text) instead.
 *
 * ponytail: it can't follow a parent's text color on native; pass the icon an
 * explicit color where that matters.
 */
export const useIconColor = (color: SvgProps["color"]): string => {
  const theme = useTheme();
  const resolved = useCurrentColor(color as never) as string;

  return !isWeb && resolved === "currentColor"
    ? (theme.primary?.get() as string)
    : resolved;
};
