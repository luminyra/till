import type { Product } from "@luminyra/console/console";
import { unauthorized } from "@luminyra/console/lib/cache";
import { type ConsoleMutationMeta, createQueryClient } from "@luminyra/console/lib/query";

import { errorAction } from "@/components/raw";
import { answered } from "@/lib/idempotency";
import { productArt } from "@/product-art";

declare module "@tanstack/react-query" {
  interface Register {
    mutationMeta: ConsoleMutationMeta;
  }
}

// What this console has of its own, whether it stands alone (main.tsx) or in
// another page (embed.tsx).

export const product: Product = { name: "till", ...productArt, errorAction };

// Whether there was a change is unknown when the way to till or till itself
// failed: the pages behind the form show what is there.
export const queryClient = (onExpired: () => void) => createQueryClient({ onExpired, changedAnyway: (error) => !answered(error) && !unauthorized(error) });
