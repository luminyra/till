import { randomToken } from "@luminyra/console/lib/oidc";
import { useState } from "react";

import { Once } from "@/lib/idempotency";

// useOnce holds the idempotency key of a page's form that moves money.
export function useOnce(): Once {
  const [once] = useState(() => new Once(randomToken));
  return once;
}
