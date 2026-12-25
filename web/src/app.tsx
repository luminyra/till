import { Booting, Leaving } from "@luminyra/console/booting";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { outlivesSession } from "@luminyra/console/lib/cache";
import { callback } from "@luminyra/console/lib/ward";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createHashHistory, RouterProvider } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import { type Session, SessionContext } from "@/context/session";
import { Login } from "@/features/auth/login";
import { NoAccess } from "@/features/auth/no-access";
import { ApiError, config as loadConfig, me as whoami } from "@/lib/api";
import { qk } from "@/lib/query-keys";
import { ward } from "@/lib/ward";
import { makeRouter } from "@/router";

const router = makeRouter({ history: createHashHistory() });

// expire ends a session that till no longer accepts; App sets it while
// someone is signed in.
let expire: (() => void) | null = null;

// expireSession signs out locally after a request was refused with 401.
// It does nothing while no one is signed in.
export function expireSession() {
  const end = expire;
  expire = null;
  end?.();
}

// The query ward sent the browser back with, read once as the page loads.
const returned = callback();

// App reads config.json, finishes a sign-in at ward, asks till who that is
// and what they may do, and shows the console to an operator: till decides
// at each call. Whoever is not signed in goes to ward's login page at once; a
// page of the console's own shows only when that did not work, or would go
// round in circles.
export function App() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const config = useQuery({ queryKey: qk.config(), queryFn: loadConfig, staleTime: Infinity, retry: false });
  const [session, setSession] = useState(() => (!returned && ward.signedIn() ? "kept" : ""));
  const back = useQuery({
    queryKey: qk.wardCallback(),
    queryFn: async () => {
      ward.forget();
      await ward.finish(returned!);
      return true;
    },
    enabled: !!returned,
    staleTime: Infinity,
    gcTime: Infinity,
    retry: false,
  });
  useEffect(() => {
    if (back.data) setSession("new");
  }, [back.data]);
  const me = useQuery({
    queryKey: qk.me(session),
    queryFn: whoami,
    enabled: config.isSuccess && session !== "",
    staleTime: Infinity,
    retry: false,
  });
  const login = useMutation({ mutationKey: ["me", "ward"], gcTime: 0, meta: { inline: true }, mutationFn: () => ward.signIn(config.data!) });

  // halted keeps the console from going to ward by itself.
  const [halted, setHalted] = useState(false);
  const forget = () => {
    ward.forget();
    queryClient.removeQueries({ predicate: (q) => !outlivesSession(q.queryKey) });
    setSession("");
  };
  const ready = me.isSuccess;
  useEffect(() => {
    if (!ready) return;
    expire = () => {
      // A session that ends right after ward gave it would end again.
      if (returned && performance.now() < 60_000) setHalted(true);
      forget();
    };
    return () => {
      expire = null;
    };
  }, [ready, queryClient]);

  // Signing out goes through ward, or its sign-on would let the browser
  // straight back in.
  const signOut = async () => {
    const elsewhere = await ward.signOutURL();
    ward.forget();
    if (elsewhere) window.location.assign(elsewhere);
    else {
      setHalted(true);
      forget();
    }
  };

  // A session kept from before that till refuses now has run out.
  const ranOut = session === "kept" && me.error instanceof ApiError && me.error.status === 401;
  const failure = login.error ?? (ranOut ? null : me.error) ?? back.error;
  const leaving = config.isSuccess && !halted && !failure && !back.isLoading && (ranOut || (session === "" && !ward.signedIn()));
  const gone = useRef(false);
  const { mutate: leave } = login;
  useEffect(() => {
    if (!leaving || gone.current) return;
    gone.current = true;
    leave();
  }, [leaving, leave]);

  if (config.isPending || back.isLoading || (back.isSuccess && session === "" && ward.signedIn())) return <Booting />;
  if (config.isError) return <ErrorAlert error={config.error} className="mx-auto mt-24 max-w-md" />;
  if (me.error instanceof ApiError && me.error.status === 403) return <NoAccess message={me.error.message} onSignOut={() => void signOut()} />;
  if (leaving) return <Leaving />;
  if (session === "" || me.isError) {
    return (
      <Login
        host={new URL(config.data.issuer).host}
        pending={login.isPending || login.isSuccess}
        error={!failure ? undefined : failure === back.error ? t("login.failed", { reason: failure.message }) : failure instanceof ApiError && failure.status === 401 ? t("login.expired") : failure.message}
        onSignIn={() => login.mutate()}
      />
    );
  }
  if (me.isPending) return <Booting />;
  const value: Session = { config: config.data, me: me.data, signOut: () => void signOut() };
  return (
    <SessionContext value={value}>
      <RouterProvider router={router} context={{ session: value, queryClient }} />
    </SessionContext>
  );
}
