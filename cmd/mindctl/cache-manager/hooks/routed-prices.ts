// USD per million input tokens by served model ID. `mindctl --claude` overwrites this file with the
// prices in the gateway config; rerun it after changing them.
export const ROUTED_INPUT_PRICES: Record<string, number> = {}
