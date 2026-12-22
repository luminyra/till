import { useLayoutEffect, useRef } from "react";

// useResetOn calls reset with key whenever key changes, and once on
// mount: a dialog's form refilled for the row it opens on, an inline
// field put back to a value saved elsewhere. It runs in a layout effect,
// before the browser paints, so the old values are never seen; reset may
// change from render to render without running it again.
export function useResetOn<T>(key: T, reset: (key: T) => void) {
  const latest = useRef(reset);
  useLayoutEffect(() => {
    latest.current = reset;
  });
  useLayoutEffect(() => {
    latest.current(key);
  }, [key]);
}
