import { createWard } from "@luminyra/console/lib/ward";

// ward is how the console signs in at ward and keeps the session, for the
// tab's life.
export const ward = createWard({ pending: "till.oidc", session: "till.session" });
