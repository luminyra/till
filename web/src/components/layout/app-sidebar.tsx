import { Sidebar } from "@luminyra/console/sidebar";
import { useLocation } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { nav, within } from "@/components/layout/nav";

export function AppSidebar() {
  const { t } = useTranslation();
  const pathname = useLocation({ select: (l) => l.pathname });
  const groups = nav.map((group) => ({
    title: group.title && t(`nav.groups.${group.title}`),
    items: group.items.map((item) => ({ to: item.to, label: t(`nav.pages.${item.label}`), icon: item.icon, active: within(pathname, item.to) })),
  }));
  return <Sidebar tagline={t("nav.tagline")} groups={groups} />;
}
