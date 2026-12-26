import type { LinkProps } from "@tanstack/react-router";
import { BookOpen, CalendarCheck, CreditCard, Landmark, LayoutDashboard, type LucideIcon, Repeat, Scale, ScrollText, Settings2, Wallet } from "lucide-react";

export interface NavItem {
  to: NonNullable<LinkProps["to"]>;
  label: "overview" | "payments" | "subscriptions" | "credit" | "disputes" | "reconciliation" | "ledger" | "audit" | "settings" | "providers";
  icon: LucideIcon;
}

export interface NavGroup {
  title?: "money" | "books" | "setup";
  items: NavItem[];
}

// nav lists the console's pages; every role sees them all, and what a
// role cannot do is left off the pages themselves.
export const nav: NavGroup[] = [
  { items: [{ to: "/", label: "overview", icon: LayoutDashboard }] },
  {
    title: "money",
    items: [
      { to: "/payments", label: "payments", icon: CreditCard },
      { to: "/subscriptions", label: "subscriptions", icon: Repeat },
      { to: "/credit", label: "credit", icon: Wallet },
      { to: "/disputes", label: "disputes", icon: Scale },
    ],
  },
  {
    title: "books",
    items: [
      { to: "/reconciliation", label: "reconciliation", icon: CalendarCheck },
      { to: "/ledger", label: "ledger", icon: BookOpen },
      { to: "/audit", label: "audit", icon: ScrollText },
    ],
  },
  {
    title: "setup",
    items: [
      { to: "/settings", label: "settings", icon: Settings2 },
      { to: "/providers", label: "providers", icon: Landmark },
    ],
  },
];

// within says whether the page at pathname is the one at path, or under it.
export function within(pathname: string, path: string): boolean {
  return pathname === path || (path !== "/" && pathname.startsWith(`${path}/`));
}
