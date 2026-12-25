import { AppMark } from "@luminyra/console/app-mark";

import { useApps } from "@/hooks/use-apps";

// AppName is an app's mark and its name.
export function AppName({ app }: { app: string }) {
  const known = useApps()(app);
  return (
    <span className="inline-flex max-w-full min-w-0 items-center gap-1.5 align-middle">
      <AppMark {...known} size="xs" beside />
      <span className="truncate">{known.name}</span>
    </span>
  );
}
