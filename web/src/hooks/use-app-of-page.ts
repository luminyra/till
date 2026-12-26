import { useHost, useHostApp } from "@luminyra/console/embed";
import { usePagePath } from "@luminyra/console/records";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";

import { useSession } from "@/context/session";

// The pages that show one app or every app, by app in their address. The
// others, such as the ledger, are of till as a whole.
const byApp = ["/", "/payments", "/subscriptions", "/credit", "/disputes", "/settings", "/audit"];

// useAppOfPage ties the app of the open page to the one picked in the page
// this console is embedded in. The page is shown once they agree, and when
// till serves that app. Where the console stands alone, always.
export function useAppOfPage(): { agreed: boolean; served: boolean } {
  const host = useHost();
  const { me } = useSession();
  const pathname = usePagePath();
  const { app: of } = useParams({ strict: false });
  const { app: only } = useSearch({ strict: false });
  const navigate = useNavigate();
  const page = of ?? (byApp.includes(pathname) ? (only ?? "") : null);
  const agreed = useHostApp(page, (next) => {
    const app = next || undefined;
    // A customer is one app's: another app has its own.
    void (of ? navigate({ to: "/credit", search: { app }, replace: true }) : navigate({ to: ".", search: (was: object) => ({ ...was, app }), replace: true }));
  });
  return { agreed, served: !host?.app || page === null || me.apps.includes(host.app) };
}

// useHostSearch is what a link to a page takes along of the app picked in the
// host.
export function useHostSearch(): (path: string) => { app: string } | undefined {
  const app = useHost()?.app;
  return (path) => (app && byApp.includes(path) ? { app } : undefined);
}
