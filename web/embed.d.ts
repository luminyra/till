// The type of ./embed, by hand: whoever embeds this console compiles its
// sources with a bundler, and does not check their types.
import type { Module } from "@luminyra/console/embed";

declare const module: Module;
export default module;
