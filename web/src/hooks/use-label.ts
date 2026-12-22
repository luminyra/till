import { useTranslation } from "react-i18next";

// useLabel names one of till's own words, such as a payment's status, in
// the console's language: label("payments.statuses", "succeeded"). A word
// the console does not know, as from a newer till, is shown as it is.
export function useLabel(): (group: string, word: string | undefined) => string {
  const { t, i18n } = useTranslation();
  return (group, word) => {
    if (!word) return "—";
    const key = `${group}.${word}`;
    return i18n.exists(key) ? t(key as "common.cancel") : word;
  };
}
