"use client";

import type {
  AccordionItemContentProps,
  AccordionItemHeaderProps,
  AccordionProps
} from "../accordion";
import { Accordion } from "../accordion";
import type { TamaguiElement } from "@tamagui/core";
import { withStaticProperties } from "@tamagui/helpers";
import type { ReactNode } from "react";
import { forwardRef } from "react";
import {
  COLLAPSIBLE_ITEM_VALUE,
  getCollapsibleValue
} from "./get-collapsible-value";

export type CollapsibleProps = Omit<
  AccordionProps,
  "children" | "value" | "defaultValue" | "collapsible" | "type"
> & {
  children?: ReactNode;
  value?: boolean;
  defaultValue?: boolean;
};

const CollapsibleFrame = forwardRef<TamaguiElement, CollapsibleProps>(
  ({ children, value, defaultValue, ...props }, forwardedRef) => {
    return (
      <Accordion
        ref={forwardedRef}
        icon="chevron"
        {...props}
        collapsible={true}
        single={true}
        type="single"
        value={getCollapsibleValue(value)}
        defaultValue={getCollapsibleValue(defaultValue)}>
        <Accordion.Item value={COLLAPSIBLE_ITEM_VALUE}>
          {children}
        </Accordion.Item>
      </Accordion>
    );
  }
);

export type CollapsibleHeaderProps = AccordionItemHeaderProps;
export type CollapsibleContentProps = AccordionItemContentProps;

export const Collapsible = withStaticProperties(CollapsibleFrame, {
  Header: Accordion.Item.Header,
  Content: Accordion.Item.Content
});

/**
 * Flat named exports for React Server Components, which cannot dot into a
 * client module (`Collapsible.Header` is undefined on the server).
 */
export const CollapsibleHeader = Accordion.Item.Header;
export const CollapsibleContent = Accordion.Item.Content;
