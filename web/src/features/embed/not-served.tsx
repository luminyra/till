import { Unserved, useHost } from "@luminyra/console/embed";
import { Button } from "@luminyra/console/ui/button";
import { Plus } from "lucide-react";
import { lazy, Suspense, useState } from "react";
import { useTranslation } from "react-i18next";

import { useMaySetUp } from "@/context/session";

const AddApp = lazy(() => import("@/features/apps/add-app").then((m) => ({ default: m.AddApp })));

// NotServed is what a page shows when the app picked in a unified console is
// none of till's, which whoever sets up apps can change on the spot.
export function NotServed() {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const app = useHost()?.app;
  const [adding, setAdding] = useState(false);
  return (
    <>
      <Unserved />
      {may && <Button className="mx-auto mt-5 flex" onClick={() => setAdding(true)}><Plus />{t("apps.add")}</Button>}
      {adding && <Suspense><AddApp appId={app} onClose={() => setAdding(false)} /></Suspense>}
    </>
  );
}
