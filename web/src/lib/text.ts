import { createInstance } from "i18next";

// i18n has this console's texts, apart from those of any other console on the
// page. i18n.ts, or the page this console is embedded in, starts it. In a
// component, useTranslation has the same.
export const i18n = createInstance();
