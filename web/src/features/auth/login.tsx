import { LogIn } from "lucide-react";
import { useTranslation } from "react-i18next";

import { ErrorAlert } from "@/components/error-alert";
import { PassPage } from "@/components/pass-page";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";

// Login shows when a sign-in did not work out, and starts another. It has
// no form: signing in and up happen on ward's login page alone.
export function Login({ host, error, pending, onSignIn }: { host: string; error?: string; pending: boolean; onSignIn: () => void }) {
  const { t } = useTranslation();
  return (
    <PassPage title={t("login.title")}>
      <div>
        <h1 className="text-title">{t("login.title")}</h1>
        <p className="mt-1.5 text-sm text-muted-foreground">{t("login.hint", { host })}</p>
      </div>
      <ErrorAlert error={error} />
      <Button size="lg" autoFocus disabled={pending} onClick={onSignIn}>
        {pending ? <Spinner data-icon="inline-start" /> : <LogIn data-icon="inline-start" />}
        {t("login.submit")}
      </Button>
    </PassPage>
  );
}
