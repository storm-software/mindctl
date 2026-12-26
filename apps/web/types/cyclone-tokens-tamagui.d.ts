// The published `@cyclone-ui/tokens/tamagui` types register the Cyclone config
// with Tamagui (`declare module "@tamagui/core"`). That registration breaks the
// copied Cyclone components' typechecking, so tsconfig `paths` points the import
// here: the same runtime value, typed as an unregistered Tamagui config.
import type { createTamagui } from "@tamagui/core";

export declare const config: ReturnType<typeof createTamagui>;
