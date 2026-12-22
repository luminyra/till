import { useSyncExternalStore } from "react";

// useMediaQuery reports whether a media query matches, and follows it.
export function useMediaQuery(query: string): boolean {
  return useSyncExternalStore(
    (change) => {
      const mql = matchMedia(query);
      mql.addEventListener("change", change);
      return () => mql.removeEventListener("change", change);
    },
    () => matchMedia(query).matches,
  );
}
