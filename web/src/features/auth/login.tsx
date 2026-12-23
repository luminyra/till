import { entryButton, EntryPage } from "@luminyra/console/entry-page";
import { Button } from "@luminyra/console/ui/button";
import { Spinner } from "@luminyra/console/ui/spinner";
import { LogIn } from "lucide-react";
import { useTranslation } from "react-i18next";

// Login shows when a sign-in did not work out, and starts another. It has
// no form: signing in and up happen on ward's login page alone.
export function Login({ host, error, pending, onSignIn }: { host: string; error?: string; pending: boolean; onSignIn: () => void }) {
  const { t } = useTranslation();
  return (
    <EntryPage title={t("login.title")} hint={t("login.hint", { host })} error={error}>
      <Button className={entryButton} autoFocus disabled={pending} onClick={onSignIn}>
        {pending ? <Spinner data-icon="inline-start" /> : <LogIn data-icon="inline-start" />}
        {t("login.submit")}
      </Button>
    </EntryPage>
  );
}
