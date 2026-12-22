import type { LinkProps } from "@tanstack/react-router";
import { BookOpen, CalendarCheck, CreditCard, LayoutDashboard, type LucideIcon, Repeat, Scale, ScrollText, Wallet } from "lucide-react";

export interface NavItem {
  to: NonNullable<LinkProps["to"]>;
  label: "overview" | "payments" | "subscriptions" | "credit" | "disputes" | "reconciliation" | "ledger" | "audit";
  icon: LucideIcon;
}

export interface NavGroup {
  title?: "money" | "books";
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
];

// within says whether the page at pathname is the one at path, or under it.
export function within(pathname: string, path: string): boolean {
  return pathname === path || (path !== "/" && pathname.startsWith(`${path}/`));
}
