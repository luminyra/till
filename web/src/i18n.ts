import type { Texts } from "@luminyra/console/lib/i18n";

import { i18n } from "@/lib/text";
import en from "@/locales/en.json";

// texts are what this console says, in English and Chinese.
export const texts: Texts = { i18n, en, zh: () => import("@/locales/zh.json") };
