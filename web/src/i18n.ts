import { startI18n } from "@luminyra/console/lib/i18n";

import en from "@/locales/en.json";

// ready settles once the detected language is loaded; the first render
// waits for it so that no key and no English shows in its place.
export const ready = startI18n({ name: "till", en, zh: () => import("@/locales/zh.json") });
