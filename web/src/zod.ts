import { z } from "zod";

// zod validates without compiling code, which the console's CSP (no
// eval) forbids. main.tsx imports this first: the router validates the
// first URL's search as it is created.
z.config({ jitless: true });
