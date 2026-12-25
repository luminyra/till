import { Crumbs } from "@luminyra/console/crumbs";
import { useLocation } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { nav, within } from "@/components/layout/nav";
import { useApps } from "@/hooks/use-apps";
import { useLabel } from "@/hooks/use-label";

// PageCrumbs names the page's group, the page and, on an item's page, the
// item. A page outside any group is named by its title alone.
export function PageCrumbs() {
  const { t } = useTranslation();
  const label = useLabel();
  const apps = useApps();
  const pathname = useLocation({ select: (l) => l.pathname });
  const group = nav.find((g) => g.items.some((i) => within(pathname, i.to)));
  const item = group?.items.find((i) => within(pathname, i.to));
  if (!group?.title || !item) return null;
  const outer = { label: t(`nav.groups.${group.title}`), wide: true };
  const list = { label: t(`nav.pages.${item.label}`), to: item.to };
  if (pathname.length <= item.to.length + 1) return <Crumbs items={[outer, list]} />;
  // A customer is under its app: the last part names the item.
  const last = decodeURIComponent(pathname.split("/").at(-1) ?? "");
  const name = item.label === "apps" ? apps(last).name : item.label === "providers" ? label("providers", last) : last;
  return <Crumbs items={[outer, list, { label: name }]} back={list} />;
}
