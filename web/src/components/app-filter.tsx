import { useHost } from "@luminyra/console/embed";
import { PickFilter } from "@luminyra/console/filters";
import { useTranslation } from "react-i18next";

import { useOptions } from "@/hooks/use-options";

// AppFilter narrows a list to one app. In a unified console the app is picked
// there, for every page.
export function AppFilter({ value, onChange }: { value: string | undefined; onChange: (app: string | undefined) => void }) {
  const { t } = useTranslation();
  const { apps } = useOptions();
  if (useHost()) return null;
  return <PickFilter label={t("common.app")} value={value} items={apps} onChange={onChange} />;
}
