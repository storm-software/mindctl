"use client";

import { BodyText } from "../body-text";
import { Dot } from "../icons";
import type { ValidationDetail as ValidationDetails } from "@stryke/types/validations";
import type { GetProps } from "@tamagui/core";
import { createStyledHOC, styled, useThemeName, View } from "@tamagui/core";
import { XStack } from "@tamagui/stacks";

const ValidationBodyText = styled(BodyText, {
  fontFamily: "caption"
});

// Only this wrapper animates. On an animated text the motion driver writes the
// resolved style inline, BodyText's default `ink` included, and that beat a
// `color` the stylesheet applies (one with a `group-hover/...` clause), so an
// error could show in `ink` instead of its theme's color.
const ValidationEnter = styled(View, {
  transition: "400ms",
  opacity: "enter:0 exit:0",
  y: "enter:10px exit:10px"
});

export const ValidationText = createStyledHOC(
  ValidationBodyText,
  (
    {
      disabled,
      showDisabledMessage = true,
      theme: themeProp,
      messages = [],
      id,
      ...props
    }: GetProps<typeof ValidationBodyText> & {
      messages?: ValidationDetails[];
      theme?: string;
      disabled?: boolean;
      /**
       * Whether a disabled field shows "This field is disabled".
       *
       * @defaultValue true
       */
      showDisabledMessage?: boolean;
    },
    forwardedRef
  ) => {
    // `createStyledHOC` consumes `theme` and wraps this render in that `Theme`,
    // so read the active theme name rather than re-theming the text: forcing a
    // `base` theme here resolved `primary` against the root theme.
    const themeName = useThemeName();
    const theme = themeProp ?? themeName;
    const showDisabledNotice = Boolean(disabled && showDisabledMessage);

    if ((messages.length === 1 && messages[0]?.message) || showDisabledNotice) {
      const message =
        (showDisabledNotice && (!theme || theme.endsWith("base"))) ||
        messages.length === 0
          ? "This field is disabled"
          : messages[0]?.message;

      return (
        <ValidationEnter>
          <ValidationBodyText ref={forwardedRef} id={id} {...props}>
            {message}
          </ValidationBodyText>
        </ValidationEnter>
      );
    } else if (messages.length === 0) {
      return null;
    }

    let heading = "Please review the following details: ";
    if (theme?.includes("danger")) {
      heading = "Please review the following errors: ";
    } else if (theme?.includes("warning")) {
      heading = "Please review the following warnings: ";
    } else if (theme?.includes("success")) {
      heading = "Successfully completed the following: ";
    }

    return (
      // The whole list is the element an `id` (for `aria-describedby`) names.
      <ValidationEnter gap="xs" id={id}>
        <ValidationBodyText ref={forwardedRef} {...props}>
          {heading}
        </ValidationBodyText>
        {messages
          .filter(message => message.message)
          .map(message => (
            <XStack key={message.message} gap="md" alignItems="center">
              <Dot variant="filled" color="primary" />
              <ValidationBodyText {...props}>
                {message.message}
              </ValidationBodyText>
            </XStack>
          ))}
      </ValidationEnter>
    );
  }
);
