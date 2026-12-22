import "i18next";

import type en from "@/locales/en.json";

// Translation keys are checked against the English resources.
declare module "i18next" {
  interface CustomTypeOptions {
    resources: { translation: typeof en };
  }
}
