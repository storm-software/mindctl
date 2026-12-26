import type { GetProps } from "@tamagui/core";
import { createStyledHOC, styled } from "@tamagui/core";
import { SizableText } from "@tamagui/text";

// NumberFlow (the web version's animated digits) is a DOM custom element, and
// importing it throws on native ("customElements doesn't exist"). Native
// shows the number with the same default Intl formatting, unanimated.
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
        {new Intl.NumberFormat().format(value)}
      </NumberTextFrame>
    );
  }
);

export type NumberTextProps = GetProps<typeof NumberText>;
