export const COLLAPSIBLE_ITEM_VALUE = "collapsible";

export const getCollapsibleValue = (value: boolean | undefined) =>
  value === undefined ? undefined : value ? COLLAPSIBLE_ITEM_VALUE : "";
