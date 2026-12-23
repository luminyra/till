import { Crumbs } from "@luminyra/console/crumbs";
import { useLocation } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { nav, within } from "@/components/layout/nav";

// PageCrumbs leads back from an item's page to its list; a list is named by
// its title alone.
export function PageCrumbs() {
  const { t } = useTranslation();
  const pathname = useLocation({ select: (l) => l.pathname });
  const item = nav.flatMap((g) => g.items).find((i) => within(pathname, i.to));
  if (!item || pathname.length <= item.to.length + 1) return null;
  const list = { label: t(`nav.pages.${item.label}`), to: item.to };
  // A customer is under its app: the last part names the item.
  return <Crumbs items={[list, { label: decodeURIComponent(pathname.split("/").at(-1) ?? "") }]} back={list} />;
}
