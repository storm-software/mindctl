"use client";

import type { ColorTokens, ThemeTokens } from "@tamagui/core";
import { createStyledHOC, getVariableValue, useTheme } from "@tamagui/core";
import type { YStackProps } from "@tamagui/stacks";
import { YStack } from "@tamagui/stacks";
import * as React from "react";
import { ActivityIndicator } from "react-native";

export type SpinnerProps = Omit<YStackProps, "children"> & {
  size?: "small" | "large";
  color?: (ColorTokens | ThemeTokens | (string & {})) | null;
};

export const Spinner: React.ForwardRefExoticComponent<
  SpinnerProps & React.RefAttributes<any>
> = createStyledHOC(YStack, (props: SpinnerProps, ref) => {
  const { size, color: colorProp = "primary", ...stackProps } = props;
  const theme = useTheme();
  const key = colorProp?.replace(/^\$/, "");
  // A theme key (`primary`, or `$primary`) or a plain CSS color.
  const color = key && theme[key] ? getVariableValue(theme[key]) : colorProp;

  return (
    <YStack ref={ref} {...stackProps}>
      <ActivityIndicator size={size} color={color} />
    </YStack>
  );
}) as any;
