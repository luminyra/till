import { Link, useLocation } from "@tanstack/react-router";
import { ChevronLeft, Search } from "lucide-react";
import { lazy, Suspense, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

import { Brand } from "@/components/layout/app-sidebar";
import { nav, within } from "@/components/layout/nav";
import { NavUser, SchemeToggle } from "@/components/layout/nav-user";
import { Breadcrumb, BreadcrumbItem, BreadcrumbLink, BreadcrumbList, BreadcrumbPage, BreadcrumbSeparator } from "@/components/ui/breadcrumb";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { SidebarTrigger } from "@/components/ui/sidebar";

// The command menu is its own chunk, loaded the first time it opens.
const CommandMenu = lazy(() => import("@/components/layout/command-menu"));

// TopBar is the header of every signed-in page: a search that jumps
// anywhere, the color scheme and who is signed in.
export function TopBar() {
  return (
    <header className="sticky top-0 z-30 flex h-16 shrink-0 items-center gap-3 bg-sidebar px-3 sm:px-6">
      <SidebarTrigger variant="ghost" className="-ml-2 size-9 rounded-lg text-muted-foreground" />
      <div className="md:hidden">
        <Brand compact />
      </div>
      <Finder />
      <div className="flex items-center gap-2 sm:ml-auto sm:gap-3">
        <SchemeToggle />
        <NavUser />
      </div>
    </header>
  );
}

// Crumbs leads back from an item's page to its list; a list is named by
// its title alone.
export function Crumbs() {
  const { t } = useTranslation();
  const pathname = useLocation({ select: (l) => l.pathname });
  const item = nav.flatMap((g) => g.items).find((i) => within(pathname, i.to));
  if (!item || pathname.length <= item.to.length + 1) return null;
  // A customer is under its app: the last part names the item.
  const raw = decodeURIComponent(pathname.split("/").at(-1) ?? "");
  const page = t(`nav.pages.${item.label}`);
  return (
    <div className="mb-4 flex min-w-0 items-center">
      <Link to={item.to} className="flex min-w-0 items-center gap-0.5 rounded-md text-sm text-muted-foreground outline-ring hover:text-foreground focus-visible:outline-2 md:hidden">
        <ChevronLeft className="size-4 shrink-0" aria-hidden="true" />
        <span className="truncate">{page}</span>
      </Link>
      <Breadcrumb aria-label={t("nav.breadcrumb")} className="hidden min-w-0 md:block">
        <BreadcrumbList className="flex-nowrap">
          <BreadcrumbItem>
            <BreadcrumbLink render={<Link to={item.to} />}>{page}</BreadcrumbLink>
          </BreadcrumbItem>
          <BreadcrumbSeparator />
          <BreadcrumbItem className="min-w-0">
            <BreadcrumbPage className="truncate">{raw}</BreadcrumbPage>
          </BreadcrumbItem>
        </BreadcrumbList>
      </Breadcrumb>
    </div>
  );
}

// Finder opens the command menu, from its button or with ⌘K / Ctrl+K.
function Finder() {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const show = (next: boolean) => {
    if (next) setLoaded(true);
    setOpen(next);
  };
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() === "k" && (e.metaKey || e.ctrlKey)) {
        e.preventDefault();
        setLoaded(true);
        setOpen((o) => !o);
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  const mac = /Mac|iPhone|iPad/.test(navigator.platform);
  return (
    <>
      <Button variant="outline" className="h-9 gap-2.5 rounded-lg border-transparent bg-card font-normal text-muted-foreground max-sm:ml-auto max-sm:size-9 max-sm:bg-transparent max-sm:px-0! max-sm:shadow-none sm:w-64 sm:justify-start xl:w-[26rem]" onClick={() => show(true)} aria-label={t("finder.open")}>
        <Search data-icon="inline-start" />
        <span className="hidden sm:inline">{t("finder.button")}</span>
        <Kbd className="ml-auto hidden lg:inline-flex">{mac ? "⌘K" : "Ctrl K"}</Kbd>
      </Button>
      {loaded && (
        <Suspense fallback={null}>
          <CommandMenu open={open} onOpenChange={show} />
        </Suspense>
      )}
    </>
  );
}
