import { useState } from "react";

import { Once } from "@/lib/idempotency";
import { randomToken } from "@/lib/oidc";

// useOnce holds the idempotency key of a page's form that moves money.
export function useOnce(): Once {
  const [once] = useState(() => new Once(randomToken));
  return once;
}
