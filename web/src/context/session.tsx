import { createContext, useContext } from "react";

import type { ConsoleConfig, Me } from "@/lib/api";

// Session is the operator who signed in, at which ward and to which till.
export interface Session {
  config: ConsoleConfig;
  me: Me;
  signOut: () => void;
}

export const SessionContext = createContext<Session | null>(null);

export function useSession(): Session {
  const session = useContext(SessionContext);
  if (!session) throw new Error("useSession must be used within a signed-in console");
  return session;
}

// useMayChange says whether the operator may change things. The console
// leaves out what they may not do; till checks every call by itself.
export const useMayChange = () => useSession().me.role === "admin";

// useMaySetUp says whether the operator may change the providers, the apps and
// what they sell, which is a role apart from refunds and credit.
export const useMaySetUp = () => !!useSession().me.settings;
