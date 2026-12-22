import i18n, { type BackendModule, type ResourceKey } from "i18next";
import LanguageDetector from "i18next-browser-languagedetector";
import { initReactI18next } from "react-i18next";
import { z } from "zod";
import zodEn from "zod/v4/locales/en.js";
import zodZh from "zod/v4/locales/zh-CN.js";

import en from "@/locales/en.json";

export const languages = { en: "English", zh: "中文" } as const;
export type Language = keyof typeof languages;

// English is bundled, as every language falls back to it; the others are
// their own chunks, fetched when they are first used.
const others: Record<Exclude<Language, "en">, () => Promise<{ default: ResourceKey }>> = {
  zh: () => import("@/locales/zh.json"),
};

const lazyLocales: BackendModule = {
  type: "backend",
  init() {},
  read(lng, _ns, done) {
    const load = others[lng as keyof typeof others];
    if (!load) return done(null, {});
    load().then(
      (m) => done(null, m.default),
      (e: unknown) => done(e instanceof Error ? e : String(e), false),
    );
  },
};

// The language follows the browser's until one is picked from the user
// menu; the pick is kept in localStorage. Validation messages from zod
// follow it too.
// The detected language may be a region's, such as zh-CN.
i18n.on("languageChanged", (lng) => {
  const zh = lng.startsWith("zh");
  document.documentElement.lang = zh ? "zh-CN" : "en";
  z.config(zh ? zodZh() : zodEn());
});

// ready settles once the detected language is loaded; the first render
// waits for it so that no key and no English shows in its place.
export const ready = i18n
  .use(lazyLocales)
  .use(LanguageDetector)
  .use(initReactI18next)
  .init({
    resources: { en: { translation: en } },
    partialBundledLanguages: true,
    supportedLngs: Object.keys(languages),
    nonExplicitSupportedLngs: true,
    load: "languageOnly",
    fallbackLng: "en",
    interpolation: { escapeValue: false },
    detection: { order: ["localStorage", "navigator"], lookupLocalStorage: "till.lang", caches: ["localStorage"] },
  });

export default i18n;
