import { useAppProfiles } from "@luminyra/console/lib/apps";
import { useCallback } from "react";

import { useSession } from "@/context/session";

// useApps names an app of till's, and draws it with AppMark, as ward does. An
// app is an ID of ward's as a rule; one that ward does not know, or while ward
// is out of reach, is named by its ID.
export function useApps() {
  const { config, me } = useSession();
  const profiles = useAppProfiles(config.issuer, me.apps);
  return useCallback((id: string) => ({ id, name: profiles.get(id)?.name || id, icon: profiles.get(id)?.icon_url }), [profiles]);
}
