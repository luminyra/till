import { Shell } from "@luminyra/console/shell";
import { Outlet } from "@tanstack/react-router";
import { lazy } from "react";

import { AppSidebar } from "@/components/layout/app-sidebar";
import { NavUser } from "@/components/layout/nav-user";
import { PageCrumbs } from "@/components/layout/page-crumbs";
import { TestMode } from "@/components/layout/test-mode";

// The command menu is its own chunk, loaded the first time it opens.
const CommandMenu = lazy(() => import("@/components/layout/command-menu"));

// AuthenticatedLayout is the signed-in console.
export function AuthenticatedLayout() {
  return (
    <Shell sidebar={<AppSidebar />} menu={CommandMenu} user={<NavUser />}>
      <PageCrumbs />
      <TestMode />
      <Outlet />
    </Shell>
  );
}
