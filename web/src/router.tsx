import { NotFound } from "@luminyra/console/not-found";
import type { RouterPlace } from "@luminyra/console/embed";
import { record, scrolls, withRecords } from "@luminyra/console/records";
import type { QueryClient } from "@tanstack/react-query";
import { type AnyRouter, createRootRouteWithContext, createRoute, createRouter, lazyRouteComponent, redirect } from "@tanstack/react-router";
import { z } from "zod";

import { AuthenticatedLayout } from "@/components/layout/authenticated-layout";
import type { Session } from "@/context/session";

interface RouterContext {
  session: Session;
  queryClient: QueryClient;
}

// Routes live in the URL's hash, so any static host serves one file for
// every page and a reload never reaches the API's paths. Each page is its
// own chunk, loaded when the page is first opened.
const root = createRootRouteWithContext<RouterContext>()({ component: AuthenticatedLayout, notFoundComponent: NotFound });
const getParentRoute = () => root;

// The filters of a list are in its address. One that makes no sense, as in
// a link typed by hand, is left out.
const text = z.coerce.string().optional().catch(undefined);
const day = z.iso.date().optional().catch(undefined);

const payments = createRoute({
  getParentRoute,
  path: "/payments",
  validateSearch: z.object({ q: text, app: text, customer: text, status: text, provider: text, currency: text, disputed: z.literal("true").optional().catch(undefined), from: day, to: day }),
  component: withRecords(lazyRouteComponent(() => import("@/features/payments"), "Payments")),
});

const subscriptions = createRoute({
  getParentRoute,
  path: "/subscriptions",
  validateSearch: z.object({ q: text, app: text, status: text, plan: text }),
  component: withRecords(lazyRouteComponent(() => import("@/features/subscriptions"), "Subscriptions")),
});

const credit = createRoute({ getParentRoute, path: "/credit", validateSearch: z.object({ customer: text, app: text, currency: text }), component: withRecords(lazyRouteComponent(() => import("@/features/credit"), "Credit")) });

const reconciliation = createRoute({ getParentRoute, path: "/reconciliation", component: withRecords(lazyRouteComponent(() => import("@/features/reconciliation"), "Reconciliation")) });

const ledger = createRoute({ getParentRoute, path: "/ledger", component: withRecords(lazyRouteComponent(() => import("@/features/ledger"), "Ledger")) });

const providers = createRoute({ getParentRoute, path: "/providers", component: withRecords(lazyRouteComponent(() => import("@/features/providers"), "Providers")) });

const routeTree = root.addChildren([
  createRoute({
    getParentRoute,
    path: "/",
    validateSearch: z.object({ days: z.union([z.literal(7), z.literal(90)]).optional().catch(undefined), app: text, currency: text }),
    component: lazyRouteComponent(() => import("@/features/overview"), "OverviewPage"),
  }),
  payments.addChildren([createRoute({ getParentRoute: () => payments, path: "$payment", ...record(lazyRouteComponent(() => import("@/features/payments/payment-detail"), "PaymentDetailPage")) })]),
  subscriptions.addChildren([createRoute({ getParentRoute: () => subscriptions, path: "$subscription", ...record(lazyRouteComponent(() => import("@/features/subscriptions/subscription-detail"), "SubscriptionDetailPage")) })]),
  credit.addChildren([createRoute({ getParentRoute: () => credit, path: "$app/$customer", ...record(lazyRouteComponent(() => import("@/features/credit/customer-detail"), "CustomerDetail")) })]),
  createRoute({ getParentRoute, path: "/disputes", validateSearch: z.object({ state: z.enum(["open", "closed"]).optional().catch(undefined), app: text }), component: lazyRouteComponent(() => import("@/features/disputes"), "Disputes") }),
  reconciliation.addChildren([createRoute({ getParentRoute: () => reconciliation, path: "$day", ...record(lazyRouteComponent(() => import("@/features/reconciliation/day-detail"), "DayDetail")) })]),
  ledger.addChildren([createRoute({ getParentRoute: () => ledger, path: "$account", ...record(lazyRouteComponent(() => import("@/features/ledger/account-detail"), "AccountDetail")) })]),
  createRoute({ getParentRoute, path: "/settings", validateSearch: z.object({ app: text }), component: lazyRouteComponent(() => import("@/features/apps/app-settings"), "AppSettingsPage") }),
  // Where the settings of apps were before.
  createRoute({
    getParentRoute,
    path: "/apps",
    beforeLoad: () => {
      throw redirect({ to: "/settings", replace: true });
    },
  }),
  createRoute({
    getParentRoute,
    path: "/apps/$id",
    beforeLoad: ({ params }) => {
      throw redirect({ to: "/settings", search: { app: params.id }, replace: true });
    },
  }),
  providers.addChildren([createRoute({ getParentRoute: () => providers, path: "$provider", ...record(lazyRouteComponent(() => import("@/features/providers/provider-detail"), "ProviderDetailPage")) })]),
  createRoute({
    getParentRoute,
    path: "/audit",
    validateSearch: z.object({ app: text, operator: text, action: text, outcome: text, resource: text, from: day, to: day }),
    component: lazyRouteComponent(() => import("@/features/audit"), "Audit"),
  }),
]);

// makeRouter makes the router of these pages, for a history and the part of the
// address before them.
export const makeRouter = (at: RouterPlace) => {
  const router = createRouter({
    routeTree,
    ...at,
    // Whoever renders the router passes the session and query client.
    context: { session: undefined!, queryClient: undefined! },
    defaultPreload: "intent",
    scrollRestoration: scrolls((): AnyRouter => router),
  });
  return router;
};

export type Router = ReturnType<typeof makeRouter>;

declare module "@tanstack/react-router" {
  interface Register {
    router: Router;
  }
}
