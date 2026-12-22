import { Outlet, useLocation } from "@tanstack/react-router";

import { AppSidebar } from "@/components/layout/app-sidebar";
import { Crumbs, TopBar } from "@/components/layout/top-bar";
import { SidebarInset, SidebarProvider } from "@/components/ui/sidebar";

// The sidebar remembers whether it is open in a cookie, as shadcn's does.
function sidebarOpen(): boolean {
  return !document.cookie.split("; ").includes("sidebar_state=false");
}

// AuthenticatedLayout is the shell of a signed-in console: the sidebar,
// the top bar and, on a sheet of its own, the page, whose blocks rise in turn as the route
// changes (.page-enter in styles.css).
export function AuthenticatedLayout() {
  const pathname = useLocation({ select: (l) => l.pathname });
  return (
    <SidebarProvider defaultOpen={sidebarOpen()}>
      <AppSidebar />
      <SidebarInset className="min-w-0 bg-sidebar">
        <TopBar />
        <div className="flex-1 bg-background md:rounded-tl-3xl">
          <main key={pathname} className="page-enter mx-auto w-full max-w-6xl p-4 pb-20 sm:p-6 lg:px-10 lg:pt-8">
            <Crumbs />
            <Outlet />
          </main>
        </div>
      </SidebarInset>
    </SidebarProvider>
  );
}
