import { Shell } from "@luminyra/console/shell";
import { Outlet } from "@tanstack/react-router";
import { lazy } from "react";

import { AppSidebar } from "@/components/layout/app-sidebar";
import { NavUser } from "@/components/layout/nav-user";
import { PageCrumbs } from "@/components/layout/page-crumbs";
import { TestMode } from "@/components/layout/test-mode";
import { NotServed } from "@/features/embed/not-served";
import { useAppOfPage } from "@/hooks/use-app-of-page";

// The command menu is its own chunk, loaded the first time it opens.
const CommandMenu = lazy(() => import("@/components/layout/command-menu"));

// AuthenticatedLayout is the signed-in console.
export function AuthenticatedLayout() {
  const { agreed, served } = useAppOfPage();
  return (
    <Shell sidebar={<AppSidebar />} menu={CommandMenu} user={<NavUser />} notices={<TestMode />}>
      <PageCrumbs />
      {agreed && (served ? <Outlet /> : <NotServed />)}
    </Shell>
  );
}
