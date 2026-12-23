import { useTranslation } from "react-i18next";

// useFailure words why a payment failed, by the code of its provider, and what
// to do about it. A code that the console does not know is told apart by the
// code itself.
export function useFailure(): (code: string) => { why: string; fix: string; known: boolean } {
  const { t, i18n } = useTranslation();
  return (code) => {
    const known = i18n.exists(`failure.${code}.why`);
    return { why: known ? t(`failure.${code}.why` as "failure.other.why") : t("failure.other.why"), fix: t((known ? `failure.${code}.fix` : "failure.other.fix") as "failure.other.fix"), known };
  };
}
